package compact_test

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
	"github.com/go-kid/ioc/configure/loader"

	"github.com/go-kid/eino-ioc/compact"
	"github.com/go-kid/eino-ioc/contextmeter"
	"github.com/go-kid/eino-ioc/kernel"
	"github.com/go-kid/eino-ioc/loop/adkchat"
	"github.com/go-kid/eino-ioc/session"
	"github.com/go-kid/eino-ioc/stream"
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

func textOf(msg *schema.AgenticMessage) string {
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

type recordingAuditor struct {
	mu      sync.Mutex
	reports []compact.Report
}

func (a *recordingAuditor) OnCompaction(_ context.Context, report compact.Report) {
	a.mu.Lock()
	a.reports = append(a.reports, report)
	a.mu.Unlock()
}

type compactHost struct {
	Loop    kernel.Loop            `wire:""`
	Plugins []kernel.RuntimePlugin `wire:""`
	Runtime kernel.Runtime
}

func (h *compactHost) AfterPropertiesSet(ctx context.Context) error {
	rt, err := h.Loop.Build(ctx)
	if err != nil {
		return err
	}
	h.Runtime = kernel.Chain(rt, h.Plugins...)
	return nil
}

func compactArgs(handoff string) string {
	data, _ := json.Marshal(map[string]string{"handoff": handoff})
	return string(data)
}

func TestCompactHardThresholdReplacesStateAndPersists(t *testing.T) {
	ctx := context.Background()
	const handoffText = "HANDOFF BODY: finish the remaining task and keep this decision."
	model := &scriptedModel{responses: []*schema.AgenticMessage{
		toolCall("compact_context", compactArgs(handoffText)),
		assistantText("final answer"),
	}}
	meter := &contextmeter.Meter{
		Window: 1000,
		Estimate: func(messages []*schema.AgenticMessage, _ []*schema.ToolInfo) int {
			for _, msg := range messages {
				if msg != nil && msg.Extra != nil {
					if v, ok := msg.Extra["eino_ioc_compacted"].(bool); ok && v {
						return 100
					}
				}
			}
			return 950
		},
	}
	auditor := &recordingAuditor{}
	store, err := session.NewJSONLStore(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	host := &compactHost{}
	cfg := "eino:\n  loop:\n    agent_name: compact-test\n    instruction: Base system instruction.\n"
	a, err := ioc.Run(
		app.SetComponents(host, model, meter, &compact.Component{}, &session.Plugin{}, store, auditor, &adkchat.Loop{}),
		app.SetConfigLoader(loader.NewRawLoader([]byte(cfg))),
	)
	if err != nil {
		t.Fatalf("ioc.Run: %v", err)
	}
	defer a.Close()

	var events []kernel.Event
	err = host.Runtime.Run(ctx, &kernel.Request{
		SessionID: "s1",
		Messages:  []*schema.AgenticMessage{schema.UserAgenticMessage("hello original user request")},
	}, func(ev kernel.Event) error { events = append(events, ev); return nil })
	if err != nil {
		t.Fatalf("Run: %v", err)
	}
	model.mu.Lock()
	calls, toolNames := model.calls, model.toolNames
	model.mu.Unlock()
	if len(calls) != 2 {
		t.Fatalf("model calls = %d, want 2", len(calls))
	}
	if len(toolNames[0]) == 0 || !contains(toolNames[0], "compact_context") {
		t.Fatalf("first call tools = %v, want compact_context", toolNames[0])
	}
	firstPrompt := allText(calls[0])
	if !strings.Contains(firstPrompt, "hard limit") || !strings.Contains(firstPrompt, "compact_context") {
		t.Fatalf("first model input missing hard notice: %q", firstPrompt)
	}
	if len(calls[1]) == 0 {
		t.Fatal("second model input empty")
	}
	var systemText, compactedText string
	var compactedMsg *schema.AgenticMessage
	for _, msg := range calls[1] {
		if msg == nil {
			continue
		}
		if msg.Role == schema.AgenticRoleTypeSystem {
			systemText += textOf(msg)
		}
		if msg.Extra != nil {
			if v, ok := msg.Extra["eino_ioc_compacted"].(bool); ok && v {
				compactedMsg = msg
				compactedText += textOf(msg)
			}
		}
	}
	if !strings.Contains(systemText, "Base system instruction.") {
		t.Fatalf("second call lost system instruction: %q", systemText)
	}
	if compactedMsg == nil || compactedMsg.Role != schema.AgenticRoleTypeUser {
		t.Fatalf("second call missing compacted user message: %+v", calls[1])
	}
	if len(calls[1]) != 2 {
		t.Fatalf("second call should be [system, compacted], got %d messages", len(calls[1]))
	}
	if !strings.Contains(compactedText, handoffText) || !strings.Contains(compactedText, "hello original user request") {
		t.Fatalf("compacted text missing handoff/user transcript: %q", compactedText)
	}
	if strings.Contains(compactedText, "hard limit") || strings.Contains(compactedText, "final answer") {
		t.Fatalf("compacted text leaked notice or final answer: %q", compactedText)
	}
	if !contains(toolNames[1], "compact_context") {
		t.Fatalf("second call must keep compact_context visible for a stable tool prefix: %v", toolNames[1])
	}
	if strings.Join(toolNames[0], ",") != strings.Join(toolNames[1], ",") {
		t.Fatalf("tool list changed between calls: %v -> %v", toolNames[0], toolNames[1])
	}

	// The raw stream still carries compact_context call/result messages for
	// audit/observers, but they are marked Internal. The typed stream layer skips
	// them, so callback/stream consumers only see the final answer.
	var internalCount int
	for _, ev := range events {
		if ev.Type != kernel.EventMessage {
			continue
		}
		if ev.Internal {
			internalCount++
			continue
		}
		if ev.Message != nil && strings.Contains(allTextOne(ev.Message), handoffText) {
			t.Fatalf("handoff leaked into a non-internal event: %+v", ev)
		}
	}
	if internalCount != 2 {
		t.Fatalf("internal compact tool call/result events = %d, want 2", internalCount)
	}
	for _, ev := range events {
		for _, typed := range stream.Normalize(ev) {
			if typed.Kind == stream.KindToolCall || typed.Kind == stream.KindToolResult {
				t.Fatalf("internal compact tool leaked into typed stream: %+v", typed)
			}
		}
	}

	auditor.mu.Lock()
	if len(auditor.reports) != 1 {
		auditor.mu.Unlock()
		t.Fatalf("audit reports = %d, want 1", len(auditor.reports))
	}
	report := auditor.reports[0]
	auditor.mu.Unlock()
	if report.Trigger != compact.TriggerThreshold || report.Handoff != handoffText || report.SessionID != "s1" || report.WindowTokens != 1000 || report.UsedTokens != 950 || report.UsedPercent != 95 {
		t.Fatalf("report = %+v", report)
	}
	if !strings.Contains(report.UserTranscript, "hello original user request") {
		t.Fatalf("report transcript = %q", report.UserTranscript)
	}

	history, err := session.LoadMessages(ctx, store, "s1")
	if err != nil {
		t.Fatal(err)
	}
	if len(history) != 2 {
		t.Fatalf("persisted history len = %d, want 2: %q", len(history), promptTexts(history))
	}
	if history[0].Extra == nil || history[0].Extra["eino_ioc_compacted"] != true || !strings.Contains(textOf(history[0]), handoffText) {
		t.Fatalf("persisted first message = %+v", history[0])
	}
	if textOf(history[1]) != "final answer" {
		t.Fatalf("persisted second message = %q", textOf(history[1]))
	}
	evRes, err := store.LoadEvents(ctx, "s1", nil)
	if err != nil {
		t.Fatal(err)
	}
	if len(evRes.Events) != 2 || evRes.Events[0].Kind != kernel.SessionEventMessagesReplaced || evRes.Events[1].Kind != kernel.SessionEventMessage {
		t.Fatalf("session events = %+v", evRes.Events)
	}
}

func contains(xs []string, want string) bool {
	for _, x := range xs {
		if x == want {
			return true
		}
	}
	return false
}

func allTextOne(msg *schema.AgenticMessage) string { return textOf(msg) }

func allText(msgs []*schema.AgenticMessage) string {
	var b strings.Builder
	for _, m := range msgs {
		b.WriteString(textOf(m))
		b.WriteString("\n")
	}
	return b.String()
}

func promptTexts(msgs []*schema.AgenticMessage) []string {
	out := make([]string, len(msgs))
	for i, m := range msgs {
		out[i] = textOf(m)
	}
	return out
}

func TestCompactSoftThresholdProactiveToolAndNoUserTranscript(t *testing.T) {
	ctx := context.Background()
	const handoffText = "SOFT HANDOFF BODY"
	model := &scriptedModel{responses: []*schema.AgenticMessage{
		toolCall("compact_context", compactArgs(handoffText)),
		assistantText("soft final answer"),
	}}
	meter := &contextmeter.Meter{
		Window: 1000,
		Estimate: func(messages []*schema.AgenticMessage, _ []*schema.ToolInfo) int {
			for _, msg := range messages {
				if msg != nil && msg.Extra != nil {
					if v, ok := msg.Extra["eino_ioc_compacted"].(bool); ok && v {
						return 100
					}
				}
			}
			return 750
		},
	}
	auditor := &recordingAuditor{}
	store, err := session.NewJSONLStore(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	host := &compactHost{}
	cfg := "eino:\n  loop:\n    agent_name: compact-soft\n    instruction: Base soft instruction.\n  compact:\n    include_user_messages: false\n"
	a, err := ioc.Run(
		app.SetComponents(host, model, meter, &compact.Component{}, &session.Plugin{}, store, auditor, &adkchat.Loop{}),
		app.SetConfigLoader(loader.NewRawLoader([]byte(cfg))),
	)
	if err != nil {
		t.Fatalf("ioc.Run: %v", err)
	}
	defer a.Close()
	if err := host.Runtime.Run(ctx, &kernel.Request{SessionID: "s2", Messages: []*schema.AgenticMessage{schema.UserAgenticMessage("hello soft request")}}, func(kernel.Event) error { return nil }); err != nil {
		t.Fatalf("Run: %v", err)
	}
	model.mu.Lock()
	calls, toolNames := model.calls, model.toolNames
	model.mu.Unlock()
	if len(calls) != 2 {
		t.Fatalf("model calls = %d, want 2", len(calls))
	}
	if !contains(toolNames[0], "compact_context") {
		t.Fatalf("first call tools = %v", toolNames[0])
	}
	if prompt := allText(calls[0]); !strings.Contains(prompt, "you may call") || !strings.Contains(prompt, "75.0%") || !strings.Contains(prompt, "compact_context") {
		t.Fatalf("first prompt missing soft notice: %q", prompt)
	}
	var compacted *schema.AgenticMessage
	for _, msg := range calls[1] {
		if msg != nil && msg.Extra != nil {
			if v, ok := msg.Extra["eino_ioc_compacted"].(bool); ok && v {
				compacted = msg
			}
		}
	}
	if compacted == nil {
		t.Fatalf("second call missing compacted message: %+v", calls[1])
	}
	text := textOf(compacted)
	if !strings.Contains(text, handoffText) {
		t.Fatalf("compacted text missing handoff: %q", text)
	}
	if strings.Contains(text, "hello soft request") || strings.Contains(text, "User messages (verbatim") {
		t.Fatalf("include_user_messages=false should omit transcript from prompt: %q", text)
	}
	if !contains(toolNames[1], "compact_context") {
		t.Fatalf("second call must keep compact_context visible: %v", toolNames[1])
	}
	if len(auditor.reports) != 1 {
		t.Fatalf("audit reports = %d, want 1", len(auditor.reports))
	}
	report := auditor.reports[0]
	if report.Trigger != compact.TriggerTool || report.Handoff != handoffText || report.UsedTokens != 750 || !strings.Contains(report.UserTranscript, "hello soft request") {
		t.Fatalf("report = %+v", report)
	}
	history, err := session.LoadMessages(ctx, store, "s2")
	if err != nil {
		t.Fatal(err)
	}
	if len(history) != 2 || history[0].Extra["eino_ioc_compacted"] != true || textOf(history[1]) != "soft final answer" {
		t.Fatalf("history = %+v", history)
	}
}

func TestCompactToolVisibleBelowSoftThreshold(t *testing.T) {
	ctx := context.Background()
	model := &scriptedModel{responses: []*schema.AgenticMessage{assistantText("low-usage answer")}}
	meter := &contextmeter.Meter{Window: 1000, Estimate: func([]*schema.AgenticMessage, []*schema.ToolInfo) int { return 200 }}
	auditor := &recordingAuditor{}
	store, err := session.NewJSONLStore(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	host := &compactHost{}
	cfg := "eino:\n  loop:\n    agent_name: compact-low\n    instruction: Base low instruction.\n"
	a, err := ioc.Run(
		app.SetComponents(host, model, meter, &compact.Component{}, &session.Plugin{}, store, auditor, &adkchat.Loop{}),
		app.SetConfigLoader(loader.NewRawLoader([]byte(cfg))),
	)
	if err != nil {
		t.Fatalf("ioc.Run: %v", err)
	}
	defer a.Close()
	if err := host.Runtime.Run(ctx, &kernel.Request{SessionID: "s3", Messages: []*schema.AgenticMessage{schema.UserAgenticMessage("hello low")}}, func(kernel.Event) error { return nil }); err != nil {
		t.Fatalf("Run: %v", err)
	}
	if len(model.calls) != 1 {
		t.Fatalf("model calls = %d, want 1", len(model.calls))
	}
	if !contains(model.toolNames[0], "compact_context") {
		t.Fatalf("compact_context must be visible below the soft threshold: %v", model.toolNames[0])
	}
	if prompt := allText(model.calls[0]); strings.Contains(prompt, "Context budget:") {
		t.Fatalf("no compaction notice expected below soft threshold: %q", prompt)
	}
	if len(auditor.reports) != 0 {
		t.Fatalf("audit reports = %d, want 0", len(auditor.reports))
	}
	history, err := session.LoadMessages(ctx, store, "s3")
	if err != nil {
		t.Fatal(err)
	}
	if len(history) != 2 || textOf(history[0]) != "hello low" || textOf(history[1]) != "low-usage answer" {
		t.Fatalf("history = %q", promptTexts(history))
	}
}
