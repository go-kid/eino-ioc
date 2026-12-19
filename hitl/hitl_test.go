package hitl_test

import (
	"context"
	"errors"
	"strings"
	"sync"
	"testing"

	"github.com/go-kid/eino-ioc/hitl"
	"github.com/go-kid/eino-ioc/kernel"
)

type questionAnswererFunc func(context.Context, *hitl.QuestionRequest) (*hitl.QuestionAnswer, error)

func (f questionAnswererFunc) AnswerQuestions(ctx context.Context, req *hitl.QuestionRequest) (*hitl.QuestionAnswer, error) {
	return f(ctx, req)
}

type approvalAnswererFunc func(context.Context, *hitl.ApprovalRequest) (hitl.ApprovalOutcome, error)

func (f approvalAnswererFunc) DecideApproval(ctx context.Context, req *hitl.ApprovalRequest) (hitl.ApprovalOutcome, error) {
	return f(ctx, req)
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

func questionRequestForTest() *hitl.QuestionRequest {
	return &hitl.QuestionRequest{Questions: []hitl.Question{{
		ID:       "q1",
		Header:   "Choose mode",
		Question: "Which implementation should I use?",
		Options: []hitl.Option{
			{Label: "Go", Description: "Recommended for this repo", Recommended: true},
			{Label: "Python"},
		},
	}}}
}

func TestQuestionsAskUsesContextAnswererAndAudits(t *testing.T) {
	ctx := kernel.WithRunInfo(context.Background(), kernel.RunInfo{RequestID: "run-1", SessionID: "sess-1", AgentID: "agent-q"})
	var gotReq *hitl.QuestionRequest
	ctx = hitl.WithQuestionAnswerer(ctx, questionAnswererFunc(func(_ context.Context, req *hitl.QuestionRequest) (*hitl.QuestionAnswer, error) {
		gotReq = req
		return &hitl.QuestionAnswer{Answers: []hitl.AnswerItem{{ID: "q1", Selected: []string{"Go"}}}}, nil
	}))
	fallbackCalled := false
	auditor := &recordingAuditor{}
	svc := &hitl.Questions{
		Answerers: []hitl.QuestionAnswerer{questionAnswererFunc(func(context.Context, *hitl.QuestionRequest) (*hitl.QuestionAnswer, error) {
			fallbackCalled = true
			return nil, errors.New("fallback should not be called")
		})},
		Auditors: []hitl.Auditor{auditor},
	}
	answer, err := svc.Ask(ctx, questionRequestForTest())
	if err != nil {
		t.Fatalf("Ask: %v", err)
	}
	if fallbackCalled {
		t.Fatal("context answerer should take precedence")
	}
	if gotReq == nil || gotReq.ID == "" || gotReq.SessionID != "sess-1" || gotReq.RunID != "run-1" || gotReq.AgentID != "agent-q" {
		t.Fatalf("answerer request = %+v", gotReq)
	}
	if len(gotReq.Questions) != 1 || len(gotReq.Questions[0].Options) != 2 || !gotReq.Questions[0].Options[0].Recommended {
		t.Fatalf("recommended option not propagated: %+v", gotReq.Questions)
	}
	if len(answer.Answers) != 1 || answer.Answers[0].Selected[0] != "Go" {
		t.Fatalf("answer = %+v", answer)
	}
	records := auditor.snapshot()
	if len(records) != 2 || records[0].Kind != hitl.AuditQuestionAsked || records[1].Kind != hitl.AuditQuestionAnswered {
		t.Fatalf("audit records = %+v", records)
	}
	if records[0].RequestID != gotReq.ID || records[1].RequestID != gotReq.ID || records[0].SessionID != "sess-1" || records[1].RunID != "run-1" || records[0].AgentID != "agent-q" {
		t.Fatalf("audit identity mismatch: %+v", records)
	}
	if records[1].Answer == nil || records[1].Answer.Answers[0].Selected[0] != "Go" || records[1].Timestamp.IsZero() {
		t.Fatalf("answered audit = %+v", records[1])
	}
}

func TestQuestionsErrNotHandledFallsThroughAndNoAnswerer(t *testing.T) {
	ctx := hitl.WithQuestionAnswerer(context.Background(), questionAnswererFunc(func(context.Context, *hitl.QuestionRequest) (*hitl.QuestionAnswer, error) {
		return nil, hitl.ErrNotHandled
	}))
	svc := &hitl.Questions{Answerers: []hitl.QuestionAnswerer{questionAnswererFunc(func(context.Context, *hitl.QuestionRequest) (*hitl.QuestionAnswer, error) {
		return &hitl.QuestionAnswer{Answers: []hitl.AnswerItem{{ID: "q1", Custom: "fallback answer"}}}, nil
	})}}
	answer, err := svc.Ask(ctx, questionRequestForTest())
	if err != nil || len(answer.Answers) != 1 || answer.Answers[0].Custom != "fallback answer" {
		t.Fatalf("fallthrough answer=%+v err=%v", answer, err)
	}

	auditor := &recordingAuditor{}
	noAnswer := &hitl.Questions{Auditors: []hitl.Auditor{auditor}}
	_, err = noAnswer.Ask(context.Background(), questionRequestForTest())
	if !errors.Is(err, hitl.ErrNoAnswerer) {
		t.Fatalf("no answerer err = %v, want ErrNoAnswerer", err)
	}
	records := auditor.snapshot()
	if len(records) != 2 || records[1].Kind != hitl.AuditQuestionAnswered || !strings.Contains(records[1].Error, "no answerer") {
		t.Fatalf("no-answerer audit = %+v", records)
	}
}

func TestQuestionValidation(t *testing.T) {
	badOrder := questionRequestForTest()
	badOrder.Questions[0].Options = []hitl.Option{{Label: "Other"}, {Label: "Go", Recommended: true}}
	if err := badOrder.Validate(); err == nil || !strings.Contains(err.Error(), "first option") {
		t.Fatalf("recommended-not-first err = %v", err)
	}
	dupID := questionRequestForTest()
	dupID.Questions = append(dupID.Questions, dupID.Questions[0])
	if err := dupID.Validate(); err == nil || !strings.Contains(err.Error(), "duplicate question id") {
		t.Fatalf("duplicate-id err = %v", err)
	}
	severalRecommended := questionRequestForTest()
	severalRecommended.Questions[0].Options[1].Recommended = true
	if err := severalRecommended.Validate(); err == nil || !strings.Contains(err.Error(), "more than one recommended") {
		t.Fatalf("multi-recommended err = %v", err)
	}
	if _, err := (&hitl.Questions{}).Ask(context.Background(), badOrder); err == nil {
		t.Fatal("Ask should validate before dispatching")
	}
}

func TestApprovalsOutcomesAndAuditPair(t *testing.T) {
	outcomes := []hitl.ApprovalOutcome{hitl.AllowedOnce, hitl.Rejected, hitl.Cancelled, hitl.Unavailable}
	for _, want := range outcomes {
		t.Run(string(want), func(t *testing.T) {
			ctx := kernel.WithRunInfo(context.Background(), kernel.RunInfo{RequestID: "run-a", SessionID: "sess-a", AgentID: "agent-a"})
			var gotReq *hitl.ApprovalRequest
			ctx = hitl.WithApprovalAnswerer(ctx, approvalAnswererFunc(func(_ context.Context, req *hitl.ApprovalRequest) (hitl.ApprovalOutcome, error) {
				gotReq = req
				return want, nil
			}))
			auditor := &recordingAuditor{}
			svc := &hitl.Approvals{Auditors: []hitl.Auditor{auditor}}
			req := &hitl.ApprovalRequest{ToolName: "delete_file", CallID: "call-1", Reason: "dangerous", Arguments: []byte(`{"path":"x"}`), Policy: hitl.PolicyAsk}
			got := svc.Request(ctx, req)
			if got != want {
				t.Fatalf("outcome = %q, want %q", got, want)
			}
			if gotReq == nil || gotReq.ID == "" || gotReq.SessionID != "sess-a" || gotReq.RunID != "run-a" || gotReq.AgentID != "agent-a" || gotReq.ToolName != "delete_file" || gotReq.CallID != "call-1" {
				t.Fatalf("answerer request = %+v", gotReq)
			}
			records := auditor.snapshot()
			if len(records) != 2 || records[0].Kind != hitl.AuditApprovalAsked || records[1].Kind != hitl.AuditApprovalDecided || records[0].RequestID != records[1].RequestID || records[0].RequestID != gotReq.ID {
				t.Fatalf("audit records = %+v", records)
			}
			if records[1].Outcome != want || records[0].ToolName != "delete_file" || records[0].CallID != "call-1" || records[0].AgentID != "agent-a" || records[0].Reason != "dangerous" || !strings.Contains(string(records[0].Arguments), `"path"`) {
				t.Fatalf("audit content = %+v", records)
			}
		})
	}
}

func TestApprovalsFailClosedAndPolicyNever(t *testing.T) {
	// No answerer -> unavailable and a complete audit pair.
	auditor := &recordingAuditor{}
	svc := &hitl.Approvals{Auditors: []hitl.Auditor{auditor}}
	if got := svc.Request(context.Background(), &hitl.ApprovalRequest{ToolName: "x", Policy: hitl.PolicyAsk}); got != hitl.Unavailable {
		t.Fatalf("no-answerer outcome = %q", got)
	}
	// Answerer error, panic and invalid outcome all fail closed.
	for name, answerer := range map[string]hitl.ApprovalAnswerer{
		"error": approvalAnswererFunc(func(context.Context, *hitl.ApprovalRequest) (hitl.ApprovalOutcome, error) {
			return "", errors.New("boom")
		}),
		"panic": approvalAnswererFunc(func(context.Context, *hitl.ApprovalRequest) (hitl.ApprovalOutcome, error) {
			panic("boom")
		}),
		"invalid": approvalAnswererFunc(func(context.Context, *hitl.ApprovalRequest) (hitl.ApprovalOutcome, error) {
			return "allowed-forever", nil
		}),
	} {
		t.Run(name, func(t *testing.T) {
			ctx := hitl.WithApprovalAnswerer(context.Background(), answerer)
			if got := (&hitl.Approvals{}).Request(ctx, &hitl.ApprovalRequest{ToolName: "x"}); got != hitl.Unavailable {
				t.Fatalf("outcome = %q, want unavailable", got)
			}
		})
	}
	// Policy never rejects deterministically without consulting an answerer.
	called := false
	ctx := hitl.WithApprovalAnswerer(context.Background(), approvalAnswererFunc(func(context.Context, *hitl.ApprovalRequest) (hitl.ApprovalOutcome, error) {
		called = true
		return hitl.AllowedOnce, nil
	}))
	if got := (&hitl.Approvals{}).Request(ctx, &hitl.ApprovalRequest{ToolName: "x", Policy: hitl.PolicyNever}); got != hitl.Rejected {
		t.Fatalf("never-policy outcome = %q", got)
	}
	if called {
		t.Fatal("policy never must not consult an answerer")
	}
	// ErrNotHandled falls through from the context answerer to the registered one.
	fallback := &hitl.Approvals{Answerers: []hitl.ApprovalAnswerer{approvalAnswererFunc(func(context.Context, *hitl.ApprovalRequest) (hitl.ApprovalOutcome, error) {
		return hitl.AllowedOnce, nil
	})}}
	ctx = hitl.WithApprovalAnswerer(context.Background(), approvalAnswererFunc(func(context.Context, *hitl.ApprovalRequest) (hitl.ApprovalOutcome, error) {
		return "", hitl.ErrNotHandled
	}))
	if got := fallback.Request(ctx, &hitl.ApprovalRequest{ToolName: "x"}); got != hitl.AllowedOnce {
		t.Fatalf("fallback outcome = %q", got)
	}
}

func TestApprovalsCancelledContext(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	called := false
	ctx = hitl.WithApprovalAnswerer(ctx, approvalAnswererFunc(func(context.Context, *hitl.ApprovalRequest) (hitl.ApprovalOutcome, error) {
		called = true
		return hitl.AllowedOnce, nil
	}))
	if got := (&hitl.Approvals{}).Request(ctx, &hitl.ApprovalRequest{ToolName: "x"}); got != hitl.Cancelled {
		t.Fatalf("cancelled context outcome = %q", got)
	}
	if called {
		t.Fatal("cancelled context must not call answerer")
	}
}
