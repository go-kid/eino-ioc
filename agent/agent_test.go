package agent_test

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"sync"
	"testing"

	"github.com/cloudwego/eino/components/model"
	"github.com/cloudwego/eino/components/tool"
	"github.com/cloudwego/eino/schema"

	"github.com/go-kid/eino-ioc"
	"github.com/go-kid/eino-ioc/agent"
	"github.com/go-kid/eino-ioc/approval"
	"github.com/go-kid/eino-ioc/compact"
	"github.com/go-kid/eino-ioc/hitl"
	"github.com/go-kid/eino-ioc/kernel"
	"github.com/go-kid/eino-ioc/prompt"
	"github.com/go-kid/eino-ioc/session"
)

type scriptedModel struct {
	mu        sync.Mutex
	calls     [][]*schema.AgenticMessage
	toolNames [][]string
	runInfos  []kernel.RunInfo
	responses []*schema.AgenticMessage
}

func (m *scriptedModel) Generate(ctx context.Context, in []*schema.AgenticMessage, opts ...model.Option) (*schema.AgenticMessage, error) {
	common := model.GetCommonOptions(&model.Options{}, opts...)
	var names []string
	for _, ti := range common.Tools {
		if ti != nil {
			names = append(names, ti.Name)
		}
	}
	m.mu.Lock()
	idx := len(m.calls)
	m.calls = append(m.calls, append([]*schema.AgenticMessage(nil), in...))
	m.toolNames = append(m.toolNames, names)
	info, _ := kernel.RunInfoFromContext(ctx)
	m.runInfos = append(m.runInfos, info)
	m.mu.Unlock()
	if idx >= len(m.responses) {
		return nil, fmt.Errorf("scriptedModel: no response for call %d", idx)
	}
	return m.responses[idx], nil
}

func (m *scriptedModel) Stream(ctx context.Context, in []*schema.AgenticMessage, opts ...model.Option) (*schema.StreamReader[*schema.AgenticMessage], error) {
	msg, err := m.Generate(ctx, in, opts...)
	if err != nil {
		return nil, err
	}
	return schema.StreamReaderFromArray([]*schema.AgenticMessage{msg}), nil
}

func assistantText(text string) *schema.AgenticMessage {
	return &schema.AgenticMessage{
		Role:          schema.AgenticRoleTypeAssistant,
		ContentBlocks: []*schema.ContentBlock{schema.NewContentBlock(&schema.AssistantGenText{Text: text})},
	}
}

func toolCall(name, args, callID string) *schema.AgenticMessage {
	return &schema.AgenticMessage{
		Role: schema.AgenticRoleTypeAssistant,
		ContentBlocks: []*schema.ContentBlock{{
			Type:             schema.ContentBlockTypeFunctionToolCall,
			FunctionToolCall: &schema.FunctionToolCall{Name: name, CallID: callID, Arguments: args},
		}},
	}
}

func messageText(msg *schema.AgenticMessage) string {
	if msg == nil {
		return ""
	}
	var b strings.Builder
	for _, block := range msg.ContentBlocks {
		if block == nil {
			continue
		}
		if block.UserInputText != nil {
			b.WriteString(block.UserInputText.Text)
		}
		if block.AssistantGenText != nil {
			b.WriteString(block.AssistantGenText.Text)
		}
	}
	return b.String()
}

func allText(msgs []*schema.AgenticMessage) string {
	var b strings.Builder
	for _, msg := range msgs {
		b.WriteString(messageText(msg))
		b.WriteByte('\n')
	}
	return b.String()
}

func firstSystemText(msgs []*schema.AgenticMessage) string {
	for _, msg := range msgs {
		if msg != nil && msg.Role == schema.AgenticRoleTypeSystem {
			return messageText(msg)
		}
	}
	return ""
}

func toolResultTexts(msgs []*schema.AgenticMessage) string {
	var b strings.Builder
	for _, msg := range msgs {
		if msg == nil {
			continue
		}
		for _, block := range msg.ContentBlocks {
			if block == nil || block.FunctionToolResult == nil {
				continue
			}
			for _, part := range block.FunctionToolResult.Content {
				if part != nil && part.Text != nil {
					b.WriteString(part.Text.Text)
				}
			}
		}
	}
	return b.String()
}

func contains(values []string, want string) bool {
	for _, value := range values {
		if value == want {
			return true
		}
	}
	return false
}

type testTool struct {
	mu    sync.Mutex
	name  string
	calls int
}

func (t *testTool) Info(context.Context) (*schema.ToolInfo, error) {
	return &schema.ToolInfo{Name: t.name, Desc: "test tool " + t.name}, nil
}

func (t *testTool) InvokableRun(_ context.Context, arguments string, _ ...tool.Option) (string, error) {
	t.mu.Lock()
	t.calls++
	t.mu.Unlock()
	return "executed:" + arguments, nil
}

func (t *testTool) count() int {
	t.mu.Lock()
	defer t.mu.Unlock()
	return t.calls
}

func TestToolRegistryResolveAndErrors(t *testing.T) {
	a, b := &testTool{name: "echo_a"}, &testTool{name: "echo_b"}
	registry, err := agent.NewToolRegistry(a, b)
	if err != nil {
		t.Fatal(err)
	}
	if got := registry.Names(); strings.Join(got, ",") != "echo_a,echo_b" {
		t.Fatalf("names = %v", got)
	}
	resolved, err := registry.Resolve(context.Background(), []string{"echo_b", "echo_a"})
	if err != nil || len(resolved) != 2 {
		t.Fatalf("resolve = %v err=%v", resolved, err)
	}
	if _, err := registry.Resolve(context.Background(), []string{"missing"}); err == nil {
		t.Fatal("expected unknown tool error")
	}
	if _, err := agent.NewToolRegistry(a, &testTool{name: "echo_a"}); err == nil {
		t.Fatal("expected duplicate tool error")
	}
}

func TestRegistryRouterBuildsTwoAgentsFromMap(t *testing.T) {
	ctx := context.Background()
	store := session.NewInMemoryStore()
	models := map[string]*scriptedModel{}
	builder := func(_ context.Context, spec *einoioc.ChatConfig) (model.AgenticModel, error) {
		m := &scriptedModel{responses: []*schema.AgenticMessage{assistantText(spec.Model + " done")}}
		models[spec.Model] = m
		return m, nil
	}
	tools, err := agent.NewToolRegistry(&testTool{name: "echo_a"}, &testTool{name: "echo_b"})
	if err != nil {
		t.Fatal(err)
	}
	factory := &agent.Factory{
		Tools:        tools,
		SessionStore: store,
		Questions:    &hitl.Questions{},
		Approvals:    &hitl.Approvals{},
		ModelBuilder: builder,
	}
	// Simulate a DB result mapped into Definitions: two agents with isolated
	// prompt/tool/middleware/session configuration.
	db := map[string]*agent.Definition{
		"alpha": {
			ID: "alpha", Version: "1", Model: &einoioc.ChatConfig{Model: "alpha-model"},
			Instruction: "alpha instruction", Tools: []string{"echo_a"},
			ContextWindow: 4000, Session: true, AskUser: true,
			Prompt: &agent.PromptSpec{
				Static:  &prompt.StaticConfig{Text: "alpha static rule"},
				Dynamic: &prompt.DynamicConfig{Text: "window={{.Window}} used={{.Used}}"},
			},
			Compact:  &compact.Config{},
			Approval: &approval.Config{Tools: []string{"echo_a"}},
		},
		"beta": {
			ID: "beta", Version: "2", Model: &einoioc.ChatConfig{Model: "beta-model"},
			Instruction: "beta instruction", Tools: []string{"echo_b"},
			Session: true,
		},
	}
	defs := []*agent.Definition{db["alpha"], db["beta"]}
	registry := agent.NewRegistry(factory)
	if err := registry.Load(ctx, defs); err != nil {
		t.Fatalf("Load: %v", err)
	}
	if got := registry.IDs(); strings.Join(got, ",") != "alpha,beta" {
		t.Fatalf("IDs = %v", got)
	}
	router := registry.Router()

	var events []kernel.Event
	if err := router.Run(ctx, &kernel.Request{ID: "req-a", AgentID: "alpha", SessionID: "same", Messages: []*schema.AgenticMessage{schema.UserAgenticMessage("hello alpha")}}, func(ev kernel.Event) error { events = append(events, ev); return nil }); err != nil {
		t.Fatalf("route alpha: %v", err)
	}
	alpha := models["alpha-model"]
	if alpha == nil || len(alpha.calls) != 1 {
		t.Fatalf("alpha model calls = %+v", alpha)
	}
	system := firstSystemText(alpha.calls[0])
	if !strings.Contains(system, "alpha instruction") || !strings.Contains(system, "alpha static rule") {
		t.Fatalf("alpha system prompt = %q", system)
	}
	if promptText := allText(alpha.calls[0]); !strings.Contains(promptText, "<dynamic_context>") || !strings.Contains(promptText, "window=4000") {
		t.Fatalf("alpha dynamic prompt missing: %q", promptText)
	}
	for _, want := range []string{"echo_a", "ask_user_question", "compact_context"} {
		if !contains(alpha.toolNames[0], want) {
			t.Fatalf("alpha tools = %v, missing %q", alpha.toolNames[0], want)
		}
	}
	if contains(alpha.toolNames[0], "echo_b") {
		t.Fatalf("alpha saw beta tool: %v", alpha.toolNames[0])
	}
	if len(alpha.runInfos) != 1 || alpha.runInfos[0].AgentID != "alpha" || alpha.runInfos[0].SessionID != "alpha/same" || alpha.runInfos[0].RequestID != "req-a" {
		t.Fatalf("alpha RunInfo = %+v", alpha.runInfos)
	}
	if len(events) == 0 || events[len(events)-1].Type != kernel.EventDone {
		t.Fatalf("alpha events = %+v", events)
	}

	if err := router.Run(ctx, &kernel.Request{ID: "req-b", AgentID: "beta", SessionID: "same", Messages: []*schema.AgenticMessage{schema.UserAgenticMessage("hello beta")}}, func(kernel.Event) error { return nil }); err != nil {
		t.Fatalf("route beta: %v", err)
	}
	beta := models["beta-model"]
	if beta == nil || len(beta.calls) != 1 {
		t.Fatalf("beta model calls = %+v", beta)
	}
	if system := firstSystemText(beta.calls[0]); !strings.Contains(system, "beta instruction") || strings.Contains(system, "alpha instruction") {
		t.Fatalf("beta system prompt = %q", system)
	}
	if strings.Join(beta.toolNames[0], ",") != "echo_b" {
		t.Fatalf("beta tools = %v", beta.toolNames[0])
	}
	if strings.Contains(allText(beta.calls[0]), "<dynamic_context>") {
		t.Fatalf("beta unexpectedly has dynamic prompt: %q", allText(beta.calls[0]))
	}
	if len(beta.runInfos) != 1 || beta.runInfos[0].AgentID != "beta" || beta.runInfos[0].SessionID != "beta/same" {
		t.Fatalf("beta RunInfo = %+v", beta.runInfos)
	}

	for _, id := range []string{"alpha/same", "beta/same"} {
		history, err := session.LoadMessages(ctx, store, id)
		if err != nil {
			t.Fatal(err)
		}
		if len(history) != 2 || !strings.Contains(allText(history), "hello ") || !strings.Contains(allText(history), " done") {
			t.Fatalf("session %q history = %q", id, allText(history))
		}
	}
	if err := router.Run(ctx, &kernel.Request{ID: "req-no-agent", SessionID: "same", Messages: []*schema.AgenticMessage{schema.UserAgenticMessage("hi")}}, func(kernel.Event) error { return nil }); err == nil {
		t.Fatal("expected AgentID-required error with two agents")
	}
	// A failed Load is atomic: the previous registry snapshot stays resolvable.
	broken := &agent.Definition{ID: "broken", Tools: []string{"echo_a", "echo_a"}}
	if err := registry.Load(ctx, []*agent.Definition{broken}); err == nil {
		t.Fatal("expected invalid definition error")
	}
	if _, err := registry.Resolve(ctx, "alpha"); err != nil {
		t.Fatalf("old snapshot should survive failed Load: %v", err)
	}
}

type testResponder struct {
	mu      sync.Mutex
	qReq    *hitl.QuestionRequest
	aReq    *hitl.ApprovalRequest
	approve bool
}

func (r *testResponder) AnswerQuestions(_ context.Context, req *hitl.QuestionRequest) (*hitl.QuestionAnswer, error) {
	r.mu.Lock()
	r.qReq = req
	r.mu.Unlock()
	selected := []string{}
	if len(req.Questions) > 0 && len(req.Questions[0].Options) > 0 {
		selected = []string{req.Questions[0].Options[0].Label}
	}
	return &hitl.QuestionAnswer{Answers: []hitl.AnswerItem{{ID: req.Questions[0].ID, Selected: selected}}}, nil
}

func (r *testResponder) DecideApproval(_ context.Context, req *hitl.ApprovalRequest) (hitl.ApprovalOutcome, error) {
	r.mu.Lock()
	r.aReq = req
	r.mu.Unlock()
	if r.approve {
		return hitl.AllowedOnce, nil
	}
	return hitl.Rejected, nil
}

func TestFactoryWiresAskUserApprovalAndToolResolution(t *testing.T) {
	askArgs, err := json.Marshal(map[string]any{"questions": []any{map[string]any{
		"id": "focus", "question": "Which path?",
		"options": []any{
			map[string]any{"label": "Recommended path", "recommended": true},
			map[string]any{"label": "Other path"},
		},
	}}})
	if err != nil {
		t.Fatal(err)
	}
	mdl := &scriptedModel{responses: []*schema.AgenticMessage{
		toolCall("ask_user_question", string(askArgs), "call-1"),
		toolCall("echo", `{"value":"abc"}`, "call-2"),
		assistantText("finished"),
	}}
	echo := &testTool{name: "echo"}
	tools, err := agent.NewToolRegistry(echo)
	if err != nil {
		t.Fatal(err)
	}
	factory := &agent.Factory{
		Tools:        tools,
		Questions:    &hitl.Questions{},
		Approvals:    &hitl.Approvals{},
		ModelBuilder: func(context.Context, *einoioc.ChatConfig) (model.AgenticModel, error) { return mdl, nil },
	}
	def := &agent.Definition{
		ID: "wired", Model: &einoioc.ChatConfig{Model: "fake"},
		Instruction: "wired instruction", Tools: []string{"echo"},
		AskUser:  true,
		Approval: &approval.Config{Tools: []string{"echo"}, Reasons: map[string]string{"echo": "echo needs review"}},
	}
	rt, err := factory.Build(context.Background(), def)
	if err != nil {
		t.Fatalf("Build: %v", err)
	}
	responder := &testResponder{}
	ctx := hitl.WithResponder(context.Background(), responder)
	if err := rt.Run(ctx, &kernel.Request{ID: "req-w", AgentID: "wired", Messages: []*schema.AgenticMessage{schema.UserAgenticMessage("please check")}}, func(kernel.Event) error { return nil }); err != nil {
		t.Fatalf("Run: %v", err)
	}
	if len(mdl.calls) != 3 {
		t.Fatalf("model calls = %d, want 3", len(mdl.calls))
	}
	if responder.qReq == nil || responder.qReq.Questions[0].Options[0].Label != "Recommended path" || !responder.qReq.Questions[0].Options[0].Recommended {
		t.Fatalf("question request = %+v", responder.qReq)
	}
	if responder.aReq == nil || responder.aReq.ToolName != "echo" || responder.aReq.CallID != "call-2" || responder.aReq.Reason != "echo needs review" {
		t.Fatalf("approval request = %+v", responder.aReq)
	}
	if !contains(mdl.toolNames[0], "echo") || !contains(mdl.toolNames[0], "ask_user_question") {
		t.Fatalf("first-call tools = %v", mdl.toolNames[0])
	}
	if got := toolResultTexts(mdl.calls[1]); !strings.Contains(got, "Recommended path") {
		t.Fatalf("ask_user result missing answer: %q", got)
	}
	if got := toolResultTexts(mdl.calls[2]); !strings.Contains(got, "APPROVAL_REJECTED") {
		t.Fatalf("approval refusal missing: %q", got)
	}
	if echo.count() != 0 {
		t.Fatalf("rejected echo executed %d time(s)", echo.count())
	}
}
