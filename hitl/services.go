package hitl

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/go-kid/eino-ioc/kernel"
	"github.com/google/uuid"
)

// Questions is the question-answer seam. Register it as an ioc component;
// askuser.Component injects it. Answerers can be registered as ioc components
// (Answerers) or attached to one run via WithQuestionAnswerer/WithResponder.
type Questions struct {
	Answerers []QuestionAnswerer `wire:",required=false"`
	Auditors  []Auditor          `wire:",required=false"`
}

// Ask validates request, resolves an answerer and waits for one answer batch.
// It is blocking by design: the tool call stays open while the answerer waits.
func (s *Questions) Ask(ctx context.Context, request *QuestionRequest) (*QuestionAnswer, error) {
	if err := request.Validate(); err != nil {
		return nil, err
	}
	req := *request
	if strings.TrimSpace(req.ID) == "" {
		req.ID = uuid.NewString()
	}
	fillIdentity(ctx, &req.SessionID, &req.RunID, &req.AgentID)

	emitAudit(ctx, s.auditors(), questionAudit(AuditQuestionAsked, &req))
	answerFailed := func(err error) (*QuestionAnswer, error) {
		rec := questionAudit(AuditQuestionAnswered, &req)
		rec.Error = err.Error()
		emitAudit(ctx, s.auditors(), rec)
		return nil, err
	}
	if err := ctx.Err(); err != nil {
		return answerFailed(err)
	}

	chain := make([]QuestionAnswerer, 0, 1+len(s.answerers()))
	if a := questionAnswererFromContext(ctx); a != nil {
		chain = append(chain, a)
	}
	chain = append(chain, s.answerers()...)

	var answer *QuestionAnswer
	var lastErr error
	for _, answerer := range chain {
		if answerer == nil {
			continue
		}
		got, err := callQuestionAnswerer(ctx, answerer, &req)
		if err != nil {
			if errors.Is(err, ErrNotHandled) {
				continue
			}
			lastErr = err
			break
		}
		if got == nil {
			lastErr = errors.New("hitl: question answerer returned a nil answer")
			break
		}
		answer = got
		break
	}
	if answer == nil {
		if lastErr == nil {
			lastErr = ErrNoAnswerer
		}
		if err := ctx.Err(); err != nil {
			lastErr = err
		}
		return answerFailed(lastErr)
	}
	if answer.Answers == nil {
		answer.Answers = []AnswerItem{}
	}
	rec := questionAudit(AuditQuestionAnswered, &req)
	rec.Answer = answer
	emitAudit(ctx, s.auditors(), rec)
	return answer, nil
}

func (s *Questions) answerers() []QuestionAnswerer {
	if s == nil {
		return nil
	}
	return s.Answerers
}

func (s *Questions) auditors() []Auditor {
	if s == nil {
		return nil
	}
	return s.Auditors
}

// Approvals is the approval seam. Register it as an ioc component;
// approval.Component injects it. Request never returns an error: every failure
// is normalized to Unavailable (fail closed) and a closed outcome is always
// returned for the caller to switch on.
type Approvals struct {
	Answerers []ApprovalAnswerer `wire:",required=false"`
	Auditors  []Auditor          `wire:",required=false"`
}

// Request asks for one approval decision. It appends an asked/decided audit
// pair with the same RequestID and returns a closed ApprovalOutcome. Only
// AllowedOnce grants the action; no outcome is remembered for future calls.
func (s *Approvals) Request(ctx context.Context, request *ApprovalRequest) ApprovalOutcome {
	if request == nil {
		return Unavailable
	}
	req := *request
	if strings.TrimSpace(req.ID) == "" {
		req.ID = uuid.NewString()
	}
	fillIdentity(ctx, &req.SessionID, &req.RunID, &req.AgentID)
	if req.Policy == "" {
		req.Policy = PolicyAsk
	}
	emitAudit(ctx, s.auditors(), approvalAudit(AuditApprovalAsked, &req))
	outcome := s.decide(ctx, &req)
	rec := approvalAudit(AuditApprovalDecided, &req)
	rec.Outcome = outcome
	emitAudit(ctx, s.auditors(), rec)
	return outcome
}

func (s *Approvals) decide(ctx context.Context, req *ApprovalRequest) ApprovalOutcome {
	if !req.Policy.Valid() {
		return Unavailable
	}
	if req.Policy == PolicyNever {
		return Rejected
	}
	if ctx.Err() != nil {
		return Cancelled
	}
	chain := make([]ApprovalAnswerer, 0, 1+len(s.answerers()))
	if a := approvalAnswererFromContext(ctx); a != nil {
		chain = append(chain, a)
	}
	chain = append(chain, s.answerers()...)
	for _, answerer := range chain {
		if answerer == nil {
			continue
		}
		outcome, err := callApprovalAnswerer(ctx, answerer, req)
		if err != nil {
			if errors.Is(err, ErrNotHandled) {
				continue
			}
			if ctx.Err() != nil {
				return Cancelled
			}
			return Unavailable
		}
		if !outcome.Valid() {
			return Unavailable
		}
		return outcome
	}
	return Unavailable
}

func (s *Approvals) answerers() []ApprovalAnswerer {
	if s == nil {
		return nil
	}
	return s.Answerers
}

func (s *Approvals) auditors() []Auditor {
	if s == nil {
		return nil
	}
	return s.Auditors
}

func callQuestionAnswerer(ctx context.Context, answerer QuestionAnswerer, req *QuestionRequest) (answer *QuestionAnswer, err error) {
	defer func() {
		if recovered := recover(); recovered != nil {
			answer = nil
			err = fmt.Errorf("hitl: question answerer panic: %v", recovered)
		}
	}()
	return answerer.AnswerQuestions(ctx, req)
}

func callApprovalAnswerer(ctx context.Context, answerer ApprovalAnswerer, req *ApprovalRequest) (outcome ApprovalOutcome, err error) {
	defer func() {
		if recovered := recover(); recovered != nil {
			outcome = Unavailable
			err = fmt.Errorf("hitl: approval answerer panic: %v", recovered)
		}
	}()
	return answerer.DecideApproval(ctx, req)
}

func fillIdentity(ctx context.Context, sessionID, runID, agentID *string) {
	info, ok := kernel.RunInfoFromContext(ctx)
	if !ok {
		return
	}
	if strings.TrimSpace(*sessionID) == "" {
		*sessionID = info.SessionID
	}
	if strings.TrimSpace(*runID) == "" {
		*runID = info.RequestID
	}
	if strings.TrimSpace(*agentID) == "" {
		*agentID = info.AgentID
	}
}

func questionAudit(kind AuditKind, req *QuestionRequest) AuditRecord {
	return AuditRecord{
		Kind:      kind,
		RequestID: req.ID,
		SessionID: req.SessionID,
		RunID:     req.RunID,
		AgentID:   req.AgentID,
		Questions: append([]Question(nil), req.Questions...),
	}
}

func approvalAudit(kind AuditKind, req *ApprovalRequest) AuditRecord {
	return AuditRecord{
		Kind:      kind,
		RequestID: req.ID,
		SessionID: req.SessionID,
		RunID:     req.RunID,
		AgentID:   req.AgentID,
		ToolName:  req.ToolName,
		CallID:    req.CallID,
		Reason:    req.Reason,
		Arguments: append(json.RawMessage(nil), req.Arguments...),
		Policy:    req.Policy,
	}
}

func emitAudit(ctx context.Context, auditors []Auditor, record AuditRecord) {
	if len(auditors) == 0 {
		return
	}
	record.Timestamp = time.Now()
	for _, auditor := range auditors {
		if auditor != nil {
			auditor.OnHITL(ctx, record)
		}
	}
}
