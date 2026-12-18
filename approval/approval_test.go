package approval_test

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"strings"
	"sync"
	"testing"

	"github.com/cloudwego/eino/adk"
	"github.com/cloudwego/eino/components/model"
	"github.com/cloudwego/eino/components/tool"
	"github.com/cloudwego/eino/schema"
	"github.com/go-kid/ioc"
	"github.com/go-kid/ioc/app"
	"github.com/go-kid/ioc/configure/loader"

	"github.com/go-kid/eino-ioc/approval"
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

func toolCall(name, args, callID string) *schema.AgenticMessage {
	return &schema.AgenticMessage{
		Role: schema.AgenticRoleTypeAssistant,
		ContentBlocks: []*schema.ContentBlock{{
			Type:             schema.ContentBlockTypeFunctionToolCall,
			FunctionToolCall: &schema.FunctionToolCall{Name: name, CallID: callID, Arguments: args},
		}},
	}
}

type sideEffectTool struct {
	mu    sync.Mutex
	name  string
	calls []string
}

func (t *sideEffectTool) Info(context.Context) (*schema.ToolInfo, error) {
	return &schema.ToolInfo{Name: t.name, Desc: "records a side effect"}, nil
}

func (t *sideEffectTool) InvokableRun(_ context.Context, arguments string, _ ...tool.Option) (string, error) {
	t.mu.Lock()
	t.calls = append(t.calls, arguments)
	t.mu.Unlock()
	return "executed:" + arguments, nil
}

func (t *sideEffectTool) count() int {
	t.mu.Lock()
	defer t.mu.Unlock()
	return len(t.calls)
}

func (t *sideEffectTool) arguments() []string {
	t.mu.Lock()
	defer t.mu.Unlock()
	return append([]string(nil), t.calls...)
}

type approvalAnswerer struct {
	mu      sync.Mutex
	reqs    []*hitl.ApprovalRequest
	outcome hitl.ApprovalOutcome
}

func (a *approvalAnswerer) DecideApproval(_ context.Context, req *hitl.ApprovalRequest) (hitl.ApprovalOutcome, error) {
	a.mu.Lock()
	a.reqs = append(a.reqs, req)
	a.mu.Unlock()
	return a.outcome, nil
}

func (a *approvalAnswerer) requests() []*hitl.ApprovalRequest {
	a.mu.Lock()
	defer a.mu.Unlock()
	return append([]*hitl.ApprovalRequest(nil), a.reqs...)
}

type recordingAuditor struct {
	mu      sync.Mutex
	records []hitl.AuditRecord
}

func (a *recordingAuditor) OnHITL(_ context.Context, record hitl.AuditRecord) {
	a.mu.Lock()
	a.records = append(a.records, record)
	a.mu.Unlock()
}

func (a *recordingAuditor) snapshot() []hitl.AuditRecord {
	a.mu.Lock()
	defer a.mu.Unlock()
	return append([]hitl.AuditRecord(nil), a.records...)
}

type approvalHost struct {
	Loop    kernel.Loop `wire:""`
	Runtime kernel.Runtime
}

func (h *approvalHost) AfterPropertiesSet(ctx context.Context) error {
	rt, err := h.Loop.Build(ctx)
	if err != nil {
		return err
	}
	h.Runtime = rt
	return nil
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

func TestApprovalGateOutcomes(t *testing.T) {
	cases := []struct {
		name            string
		answererOutcome hitl.ApprovalOutcome
		withAnswerer    bool
		policy          string
		wantOutcome     hitl.ApprovalOutcome
		wantCode        string
		wantSideEffect  int
		wantAsked       bool
	}{
		{name: "allowed once", answererOutcome: hitl.AllowedOnce, withAnswerer: true, policy: "ask", wantOutcome: hitl.AllowedOnce, wantSideEffect: 1, wantAsked: true},
		{name: "rejected", answererOutcome: hitl.Rejected, withAnswerer: true, policy: "ask", wantOutcome: hitl.Rejected, wantCode: "APPROVAL_REJECTED", wantSideEffect: 0, wantAsked: true},
		{name: "never policy", answererOutcome: hitl.AllowedOnce, withAnswerer: true, policy: "never", wantOutcome: hitl.Rejected, wantCode: "APPROVAL_REJECTED", wantSideEffect: 0, wantAsked: false},
		{name: "no answerer", withAnswerer: false, policy: "ask", wantOutcome: hitl.Unavailable, wantCode: "APPROVAL_UNAVAILABLE", wantSideEffect: 0, wantAsked: false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			const toolName = "dangerous_write"
			args := `{"value":"abc"}`
			model := &scriptedModel{responses: []*schema.AgenticMessage{
				toolCall(toolName, args, "call-1"),
				assistantText("handled"),
			}}
			effect := &sideEffectTool{name: toolName}
			auditor := &recordingAuditor{}
			host := &approvalHost{}
			cfg := "eino:\n" +
				"  loop:\n" +
				"    agent_name: approval-test\n" +
				"  approval:\n" +
				"    policy: " + tc.policy + "\n" +
				"    tools: [dangerous_write]\n" +
				"    reasons:\n" +
				"      dangerous_write: writing this value requires confirmation\n"
			a, err := ioc.Run(
				app.SetComponents(host, model, effect, &hitl.Approvals{}, auditor, &approval.Component{}, &adkchat.Loop{}),
				app.SetConfigLoader(loader.NewRawLoader([]byte(cfg))),
			)
			if err != nil {
				t.Fatalf("ioc.Run: %v", err)
			}
			defer a.Close()

			answerer := &approvalAnswerer{outcome: tc.answererOutcome}
			ctx := context.Background()
			if tc.withAnswerer {
				ctx = hitl.WithApprovalAnswerer(ctx, answerer)
			}
			if err := host.Runtime.Run(ctx, &kernel.Request{
				ID:        "run-approval",
				SessionID: "sess-approval",
				Messages:  []*schema.AgenticMessage{schema.UserAgenticMessage("do the dangerous write")},
			}, func(kernel.Event) error { return nil }); err != nil {
				t.Fatalf("Run: %v", err)
			}
			if len(model.calls) != 2 {
				t.Fatalf("model calls = %d, want 2", len(model.calls))
			}
			if got := effect.count(); got != tc.wantSideEffect {
				t.Fatalf("side effects = %d, want %d (args=%v)", got, tc.wantSideEffect, effect.arguments())
			}
			reqs := answerer.requests()
			if tc.wantAsked {
				if len(reqs) != 1 {
					t.Fatalf("approval answerer calls = %d, want 1", len(reqs))
				}
				req := reqs[0]
				if req.ID == "" || req.SessionID != "sess-approval" || req.RunID != "run-approval" || req.ToolName != toolName || req.CallID != "call-1" || req.Policy != hitl.PolicyAsk {
					t.Fatalf("approval request = %+v", req)
				}
				if req.Reason != "writing this value requires confirmation" {
					t.Fatalf("approval reason = %q", req.Reason)
				}
				if !strings.Contains(string(req.Arguments), `"abc"`) {
					t.Fatalf("approval arguments = %s", req.Arguments)
				}
			} else if len(reqs) != 0 {
				t.Fatalf("approval answerer should not be called, got %d request(s)", len(reqs))
			}

			records := auditor.snapshot()
			if len(records) != 2 || records[0].Kind != hitl.AuditApprovalAsked || records[1].Kind != hitl.AuditApprovalDecided {
				t.Fatalf("audit records = %+v", records)
			}
			if records[0].RequestID == "" || records[0].RequestID != records[1].RequestID || records[1].Outcome != tc.wantOutcome || records[0].ToolName != toolName || records[0].CallID != "call-1" || records[0].SessionID != "sess-approval" || records[0].RunID != "run-approval" {
				t.Fatalf("audit content = %+v", records)
			}
			if tc.wantOutcome != hitl.AllowedOnce && len(reqs) == 1 && records[0].RequestID != reqs[0].ID {
				t.Fatalf("audit/req ID mismatch: audit=%q req=%q", records[0].RequestID, reqs[0].ID)
			}

			resultText := toolResultTexts(model.calls[1])
			if tc.wantSideEffect == 1 {
				if !strings.Contains(resultText, "executed:") || !strings.Contains(resultText, "abc") {
					t.Fatalf("allowed tool result = %q", resultText)
				}
			} else {
				if !strings.Contains(resultText, tc.wantCode) {
					t.Fatalf("refusal result %q missing code %q", resultText, tc.wantCode)
				}
				if strings.Contains(resultText, "executed:") {
					t.Fatalf("denied call produced side-effect result: %q", resultText)
				}
			}
			// The approval middleware must not change the model tool list.
			if len(model.toolNames[0]) != 1 || model.toolNames[0][0] != toolName {
				t.Fatalf("first-call tools = %v", model.toolNames[0])
			}
		})
	}
}

func TestApprovalConfigValidation(t *testing.T) {
	if err := (&approval.Component{}).AfterPropertiesSet(); err == nil {
		t.Fatal("expected error for missing hitl.Approvals")
	}
	bad := &approval.Component{Approvals: &hitl.Approvals{}, Config: &approval.Config{Policy: "always"}}
	if err := bad.AfterPropertiesSet(); err == nil {
		t.Fatal("expected error for invalid policy")
	}
	badTool := &approval.Component{Approvals: &hitl.Approvals{}, Config: &approval.Config{Tools: []string{"  "}}}
	if err := badTool.AfterPropertiesSet(); err == nil {
		t.Fatal("expected error for empty tool name")
	}
	ok := &approval.Component{Approvals: &hitl.Approvals{}, Config: &approval.Config{Tools: []string{"delete_file"}}}
	if err := ok.AfterPropertiesSet(); err != nil {
		t.Fatalf("default policy should be ask: %v", err)
	}
}

var _ = json.Marshal

func TestApprovalWrappersDenyAllToolCallForms(t *testing.T) {
	comp := &approval.Component{Approvals: &hitl.Approvals{}, Config: &approval.Config{Tools: []string{"gated"}}}
	if err := comp.AfterPropertiesSet(); err != nil {
		t.Fatal(err)
	}
	ctx := hitl.WithApprovalAnswerer(context.Background(), &approvalAnswerer{outcome: hitl.Rejected})
	tCtx := &adk.ToolContext{Name: "gated", CallID: "call-9"}
	args := `{"value":"abc"}`

	endpointCalled := false
	invokable, err := comp.WrapInvokableToolCall(ctx, func(context.Context, string, ...tool.Option) (string, error) {
		endpointCalled = true
		return "executed", nil
	}, tCtx)
	if err != nil {
		t.Fatal(err)
	}
	text, err := invokable(ctx, args)
	if err != nil {
		t.Fatal(err)
	}
	if endpointCalled || !strings.Contains(text, "APPROVAL_REJECTED") {
		t.Fatalf("invokable denial text=%q called=%v", text, endpointCalled)
	}

	endpointCalled = false
	streamable, err := comp.WrapStreamableToolCall(ctx, func(context.Context, string, ...tool.Option) (*schema.StreamReader[string], error) {
		endpointCalled = true
		return schema.StreamReaderFromArray([]string{"executed"}), nil
	}, tCtx)
	if err != nil {
		t.Fatal(err)
	}
	stream, err := streamable(ctx, args)
	if err != nil {
		t.Fatal(err)
	}
	if got := readStringStream(t, stream); endpointCalled || !strings.Contains(got, "APPROVAL_REJECTED") {
		t.Fatalf("streamable denial text=%q called=%v", got, endpointCalled)
	}

	endpointCalled = false
	enhanced, err := comp.WrapEnhancedInvokableToolCall(ctx, func(context.Context, *schema.ToolArgument, ...tool.Option) (*schema.ToolResult, error) {
		endpointCalled = true
		return &schema.ToolResult{Parts: []schema.ToolOutputPart{{Type: schema.ToolPartTypeText, Text: "executed"}}}, nil
	}, tCtx)
	if err != nil {
		t.Fatal(err)
	}
	enhancedResult, err := enhanced(ctx, &schema.ToolArgument{Text: args})
	if err != nil {
		t.Fatal(err)
	}
	if got := toolResultText(enhancedResult); endpointCalled || !strings.Contains(got, "APPROVAL_REJECTED") {
		t.Fatalf("enhanced denial text=%q called=%v", got, endpointCalled)
	}

	endpointCalled = false
	enhancedStream, err := comp.WrapEnhancedStreamableToolCall(ctx, func(context.Context, *schema.ToolArgument, ...tool.Option) (*schema.StreamReader[*schema.ToolResult], error) {
		endpointCalled = true
		return schema.StreamReaderFromArray([]*schema.ToolResult{{Parts: []schema.ToolOutputPart{{Type: schema.ToolPartTypeText, Text: "executed"}}}}), nil
	}, tCtx)
	if err != nil {
		t.Fatal(err)
	}
	es, err := enhancedStream(ctx, &schema.ToolArgument{Text: args})
	if err != nil {
		t.Fatal(err)
	}
	defer es.Close()
	var got strings.Builder
	for {
		chunk, recvErr := es.Recv()
		if errors.Is(recvErr, io.EOF) {
			break
		}
		if recvErr != nil {
			t.Fatal(recvErr)
		}
		got.WriteString(toolResultText(chunk))
	}
	if endpointCalled || !strings.Contains(got.String(), "APPROVAL_REJECTED") {
		t.Fatalf("enhanced streamable denial text=%q called=%v", got.String(), endpointCalled)
	}
}

func readStringStream(t *testing.T, stream *schema.StreamReader[string]) string {
	t.Helper()
	defer stream.Close()
	var b strings.Builder
	for {
		chunk, err := stream.Recv()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			t.Fatal(err)
		}
		b.WriteString(chunk)
	}
	return b.String()
}

func toolResultText(result *schema.ToolResult) string {
	if result == nil {
		return ""
	}
	var b strings.Builder
	for _, part := range result.Parts {
		b.WriteString(part.Text)
	}
	return b.String()
}
