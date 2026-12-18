package cli_test

import (
	"bytes"
	"context"
	"strings"
	"testing"

	"github.com/cloudwego/eino/schema"
	"github.com/go-kid/eino-ioc/channel/cli"
	"github.com/go-kid/eino-ioc/hitl"
	"github.com/go-kid/eino-ioc/kernel"
)

type funcRuntime func(context.Context, *kernel.Request, kernel.EmitFunc) error

func (f funcRuntime) Run(ctx context.Context, req *kernel.Request, emit kernel.EmitFunc) error {
	return f(ctx, req, emit)
}

func textAgentMessage(text string) *schema.AgenticMessage {
	return &schema.AgenticMessage{
		Role:          schema.AgenticRoleTypeAssistant,
		ContentBlocks: []*schema.ContentBlock{schema.NewContentBlock(&schema.AssistantGenText{Text: text})},
	}
}

func TestRunOnceDrivesQuestionAndApproval(t *testing.T) {
	for _, tc := range []struct {
		name            string
		approvalAnswer  string
		wantOutcome     hitl.ApprovalOutcome
		wantOutcomeText string
	}{
		{name: "allow once", approvalAnswer: "y", wantOutcome: hitl.AllowedOnce, wantOutcomeText: "→ allowed-once"},
		{name: "reject", approvalAnswer: "n", wantOutcome: hitl.Rejected, wantOutcomeText: "→ rejected"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			in := strings.NewReader("1\n" + tc.approvalAnswer + "\n")
			var out bytes.Buffer
			questions := &hitl.Questions{}
			approvals := &hitl.Approvals{}
			var gotAnswer hitl.AnswerItem
			var gotOutcome hitl.ApprovalOutcome
			var gotSession, gotRequestID string
			rt := funcRuntime(func(ctx context.Context, req *kernel.Request, emit kernel.EmitFunc) error {
				gotSession, gotRequestID = req.SessionID, req.ID
				answer, err := questions.Ask(ctx, &hitl.QuestionRequest{Questions: []hitl.Question{{
					ID:       "focus",
					Header:   "Focus",
					Question: "Which focus?",
					Options: []hitl.Option{
						{Label: "Architecture", Description: "overview", Recommended: true},
						{Label: "Tests"},
					},
				}}})
				if err != nil {
					return err
				}
				gotAnswer = answer.Answers[0]
				gotOutcome = approvals.Request(ctx, &hitl.ApprovalRequest{
					ToolName:  "read_file",
					CallID:    "call-1",
					Reason:    "read check",
					Arguments: []byte(`{"path":"README.md"}`),
					Policy:    hitl.PolicyAsk,
				})
				if err := emit(kernel.Event{Type: kernel.EventMessage, AgentName: "agent", Role: schema.AgenticRoleTypeAssistant, Message: textAgentMessage("final")}); err != nil {
					return err
				}
				return emit(kernel.Event{Type: kernel.EventDone})
			})
			ch, err := cli.New(rt, cli.Config{In: in, Out: &out, Prompt: "test> ", SessionID: "sess-test"})
			if err != nil {
				t.Fatal(err)
			}
			if err := ch.RunOnce(context.Background(), "please view"); err != nil {
				t.Fatalf("RunOnce: %v", err)
			}
			if gotSession != "sess-test" || gotRequestID == "" {
				t.Fatalf("request identity session=%q id=%q", gotSession, gotRequestID)
			}
			if gotAnswer.ID != "focus" || len(gotAnswer.Selected) != 1 || gotAnswer.Selected[0] != "Architecture" {
				t.Fatalf("question answer = %+v", gotAnswer)
			}
			if gotOutcome != tc.wantOutcome {
				t.Fatalf("approval outcome = %q, want %q", gotOutcome, tc.wantOutcome)
			}
			text := out.String()
			for _, want := range []string{
				"test> please view",
				"[question 1/1] Which focus?",
				"1. Architecture (recommended) — overview",
				"2. Tests",
				"→ Architecture",
				"[approval] tool \"read_file\" requires human approval",
				"reason: read check",
				"args: {\"path\":\"README.md\"}",
				tc.wantOutcomeText,
				"[assistant] final",
			} {
				if !strings.Contains(text, want) {
					t.Fatalf("output missing %q:\n%s", want, text)
				}
			}
		})
	}
}

func TestRunREPLAndExit(t *testing.T) {
	var out bytes.Buffer
	calls := 0
	rt := funcRuntime(func(_ context.Context, req *kernel.Request, emit kernel.EmitFunc) error {
		calls++
		if len(req.Messages) != 1 || req.Messages[0].ContentBlocks[0].UserInputText.Text != "hello" {
			t.Fatalf("turn request = %+v", req.Messages)
		}
		if err := emit(kernel.Event{Type: kernel.EventMessage, AgentName: "agent", Role: schema.AgenticRoleTypeAssistant, Message: textAgentMessage("ok")}); err != nil {
			return err
		}
		return emit(kernel.Event{Type: kernel.EventDone})
	})
	ch, err := cli.New(rt, cli.Config{In: strings.NewReader("hello\n/quit\n"), Out: &out, Prompt: "repl> "})
	if err != nil {
		t.Fatal(err)
	}
	if err := ch.Run(context.Background()); err != nil {
		t.Fatalf("Run: %v", err)
	}
	if calls != 1 {
		t.Fatalf("calls = %d, want 1", calls)
	}
	if !strings.Contains(out.String(), "[assistant] ok") || !strings.Contains(out.String(), "repl> ") {
		t.Fatalf("output = %q", out.String())
	}
}
