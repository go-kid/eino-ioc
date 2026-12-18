package askuser_test

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"sync"
	"testing"

	"github.com/cloudwego/eino/components/model"
	"github.com/cloudwego/eino/schema"
	"github.com/go-kid/ioc"
	"github.com/go-kid/ioc/app"

	"github.com/go-kid/eino-ioc/askuser"
	"github.com/go-kid/eino-ioc/hitl"
	"github.com/go-kid/eino-ioc/kernel"
	"github.com/go-kid/eino-ioc/loop/adkchat"
)

type scriptedModel struct {
	mu        sync.Mutex
	calls     [][]*schema.AgenticMessage
	toolNames [][]string
	responses []*schema.AgenticMessage
}

func (m *scriptedModel) Generate(_ context.Context, in []*schema.AgenticMessage, opts ...model.Option) (*schema.AgenticMessage, error) {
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

func toolCall(name, args string) *schema.AgenticMessage {
	return &schema.AgenticMessage{
		Role: schema.AgenticRoleTypeAssistant,
		ContentBlocks: []*schema.ContentBlock{{
			Type:             schema.ContentBlockTypeFunctionToolCall,
			FunctionToolCall: &schema.FunctionToolCall{Name: name, CallID: "call-1", Arguments: args},
		}},
	}
}

type askHost struct {
	Loop    kernel.Loop `wire:""`
	Runtime kernel.Runtime
}

func (h *askHost) AfterPropertiesSet(ctx context.Context) error {
	rt, err := h.Loop.Build(ctx)
	if err != nil {
		return err
	}
	h.Runtime = rt
	return nil
}

func newAskFixture(t *testing.T, responses []*schema.AgenticMessage) (*askHost, *scriptedModel, func()) {
	t.Helper()
	model := &scriptedModel{responses: responses}
	host := &askHost{}
	a, err := ioc.Run(app.SetComponents(host, model, &hitl.Questions{}, &askuser.Component{}, &adkchat.Loop{}))
	if err != nil {
		t.Fatalf("ioc.Run: %v", err)
	}
	return host, model, func() { a.Close() }
}

type recordAnswerer struct {
	mu     sync.Mutex
	req    *hitl.QuestionRequest
	answer *hitl.QuestionAnswer
}

func (a *recordAnswerer) AnswerQuestions(_ context.Context, req *hitl.QuestionRequest) (*hitl.QuestionAnswer, error) {
	a.mu.Lock()
	a.req = req
	a.mu.Unlock()
	return a.answer, nil
}

func allJSON(msgs []*schema.AgenticMessage) string {
	data, _ := json.Marshal(msgs)
	return string(data)
}

func TestAskUserQuestionReturnsRecommendedAnswer(t *testing.T) {
	args, err := json.Marshal(map[string]any{"questions": []any{map[string]any{
		"id":       "q1",
		"header":   "Choose mode",
		"question": "Which implementation should I use?",
		"options": []any{
			map[string]any{"label": "Go", "description": "Works with this repo", "recommended": true},
			map[string]any{"label": "Python"},
		},
	}}})
	if err != nil {
		t.Fatal(err)
	}
	host, model, closeApp := newAskFixture(t, []*schema.AgenticMessage{
		toolCall("ask_user_question", string(args)),
		assistantText("done"),
	})
	defer closeApp()

	answerer := &recordAnswerer{answer: &hitl.QuestionAnswer{Answers: []hitl.AnswerItem{{ID: "q1", Selected: []string{"Go"}}}}}
	ctx := hitl.WithQuestionAnswerer(context.Background(), answerer)
	err = host.Runtime.Run(ctx, &kernel.Request{
		ID:        "run-ask",
		SessionID: "sess-ask",
		Messages:  []*schema.AgenticMessage{schema.UserAgenticMessage("please decide")},
	}, func(kernel.Event) error { return nil })
	if err != nil {
		t.Fatalf("Run: %v", err)
	}
	if len(model.calls) != 2 {
		t.Fatalf("model calls = %d, want 2", len(model.calls))
	}
	answerer.mu.Lock()
	req := answerer.req
	answerer.mu.Unlock()
	if req == nil {
		t.Fatal("answerer was not called")
	}
	if req.ID == "" || req.SessionID != "sess-ask" || req.RunID != "run-ask" {
		t.Fatalf("question request identity = %+v", req)
	}
	if len(req.Questions) != 1 || len(req.Questions[0].Options) != 2 {
		t.Fatalf("question request = %+v", req.Questions)
	}
	opt := req.Questions[0].Options[0]
	if opt.Label != "Go" || !opt.Recommended || opt.Description != "Works with this repo" {
		t.Fatalf("recommended option = %+v", opt)
	}
	if req.Questions[0].Options[1].Recommended {
		t.Fatalf("second option unexpectedly recommended: %+v", req.Questions[0].Options)
	}
	for i, names := range model.toolNames {
		if !contains(names, "ask_user_question") {
			t.Fatalf("call %d tools = %v, want ask_user_question", i, names)
		}
	}
	if first, second := strings.Join(model.toolNames[0], ","), strings.Join(model.toolNames[1], ","); first != second {
		t.Fatalf("tool list changed between calls: %q -> %q", first, second)
	}
	resultText := toolResultTexts(model.calls[1])
	if !strings.Contains(resultText, `"answers"`) || !strings.Contains(resultText, `"Go"`) {
		t.Fatalf("second model input missing answer tool result: %q", resultText)
	}
}

func TestAskUserQuestionNoAnswererReturnsToolError(t *testing.T) {
	args, err := json.Marshal(map[string]any{"questions": []any{map[string]any{
		"id": "q1", "question": "Any missing details?",
	}}})
	if err != nil {
		t.Fatal(err)
	}
	host, model, closeApp := newAskFixture(t, []*schema.AgenticMessage{
		toolCall("ask_user_question", string(args)),
		assistantText("no answer channel"),
	})
	defer closeApp()
	if err := host.Runtime.Run(context.Background(), &kernel.Request{ID: "run-ask-2", Messages: []*schema.AgenticMessage{schema.UserAgenticMessage("hi")}}, func(kernel.Event) error { return nil }); err != nil {
		t.Fatalf("Run: %v", err)
	}
	if len(model.calls) != 2 {
		t.Fatalf("model calls = %d, want 2", len(model.calls))
	}
	resultText := toolResultTexts(model.calls[1])
	if !strings.Contains(resultText, "no_user_answerer") {
		t.Fatalf("missing structured no-answerer result: %q", resultText)
	}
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
