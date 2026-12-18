// Package approval provides a system-enforced human approval gate for tool
// calls. It is a typed ChatModelAgentMiddleware: matching calls are paused
// before the tool body runs and resolved through hitl.Approvals.
//
// The gate is fail-closed. Only hitl.AllowedOnce executes the wrapped tool;
// rejection, cancellation, a missing answerer, an answerer error or an invalid
// outcome all produce a model-visible refusal result without side effects.
// Grants are one-shot: the next call asks again.
//
// Approval is policy/configuration, not a model tool. A model cannot skip a
// configured approval, and ask_user_question answers do not grant permission.
package approval

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"

	"github.com/cloudwego/eino/adk"
	"github.com/cloudwego/eino/components/tool"
	"github.com/cloudwego/eino/schema"
	"github.com/go-kid/eino-ioc/hitl"
)

// Error codes used in refusal tool results (and suitable for audit consumers).
const (
	CodeRejected    = "APPROVAL_REJECTED"
	CodeCancelled   = "APPROVAL_CANCELLED"
	CodeUnavailable = "APPROVAL_UNAVAILABLE"
)

// Config is the optional ioc config subtree bound from "eino.approval".
type Config struct {
	// Policy is "ask" (default) or "never". never rejects matching calls
	// without prompting anyone (the unattended/CI stance).
	Policy string `yaml:"policy" json:"policy"`
	// Tools lists exact tool names whose calls require approval.
	Tools []string `yaml:"tools" json:"tools"`
	// Reasons optionally supplies a human-readable reason per tool name.
	Reasons map[string]string `yaml:"reasons" json:"reasons"`
	// Reason is the fallback reason when Reasons has no entry for a tool.
	Reason string `yaml:"reason" json:"reason"`
}

type resolvedConfig struct {
	policy  hitl.ApprovalPolicy
	reasons map[string]string
}

// Component is an ioc middleware component implementing the typed
// ChatModelAgentMiddleware. Register hitl.Approvals and this component; ioc
// injects the middleware into adkchat.Loop.Handlers and the approval service
// into Component.Approvals.
type Component struct {
	adk.TypedBaseChatModelAgentMiddleware[*schema.AgenticMessage]
	Approvals *hitl.Approvals `wire:""`
	Config    *Config         `prefix:"eino.approval,required=false"`

	cfg         resolvedConfig
	initialized bool
}

// AfterPropertiesSet validates the policy and builds the tool-name -> reason map.
func (c *Component) AfterPropertiesSet() error {
	if c == nil {
		return errors.New("approval: nil component")
	}
	if c.Approvals == nil {
		return errors.New("approval: hitl.Approvals is required; register &hitl.Approvals{}")
	}
	var raw Config
	if c.Config != nil {
		raw = *c.Config
	}
	policy := hitl.ApprovalPolicy(strings.ToLower(strings.TrimSpace(raw.Policy)))
	if policy == "" {
		policy = hitl.PolicyAsk
	}
	if !policy.Valid() {
		return fmt.Errorf("approval: policy must be ask or never, got %q", raw.Policy)
	}
	reasons := make(map[string]string, len(raw.Tools))
	for _, configured := range raw.Tools {
		name := strings.TrimSpace(configured)
		if name == "" {
			return errors.New("approval: tools must not contain an empty tool name")
		}
		reason := strings.TrimSpace(raw.Reasons[name])
		if reason == "" {
			reason = strings.TrimSpace(raw.Reason)
		}
		if reason == "" {
			reason = fmt.Sprintf("tool %q requires human approval", name)
		}
		reasons[name] = reason
	}
	c.cfg = resolvedConfig{policy: policy, reasons: reasons}
	c.initialized = true
	return nil
}

// authorize returns a refusal result when the wrapped call must not run.
// A nil refusal means the call may proceed. A non-nil error aborts the call
// (for example when the caller context was cancelled).
func (c *Component) authorize(ctx context.Context, tCtx *adk.ToolContext, arguments string) (*refusalResult, error) {
	if c == nil || !c.initialized || c.Approvals == nil {
		return nil, errors.New("approval: Component is not initialized")
	}
	if tCtx == nil {
		return nil, errors.New("approval: missing tool context")
	}
	reason, required := c.cfg.reasons[tCtx.Name]
	if !required {
		return nil, nil
	}
	req := &hitl.ApprovalRequest{
		ToolName: tCtx.Name,
		CallID:   tCtx.CallID,
		Reason:   reason,
		Policy:   c.cfg.policy,
	}
	if strings.TrimSpace(arguments) != "" {
		req.Arguments = json.RawMessage(arguments)
	}
	outcome := c.Approvals.Request(ctx, req)
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	switch outcome {
	case hitl.AllowedOnce:
		return nil, nil
	case hitl.Rejected:
		return newRefusal(outcome, tCtx.Name, tCtx.CallID), nil
	case hitl.Cancelled:
		return newRefusal(outcome, tCtx.Name, tCtx.CallID), nil
	case hitl.Unavailable:
		return newRefusal(outcome, tCtx.Name, tCtx.CallID), nil
	default:
		return newRefusal(hitl.Unavailable, tCtx.Name, tCtx.CallID), nil
	}
}

type refusalResult struct {
	text string
}

func newRefusal(outcome hitl.ApprovalOutcome, toolName, callID string) *refusalResult {
	code := CodeUnavailable
	errCode := "approval_unavailable"
	message := fmt.Sprintf("tool %q requires approval, but no approval channel is available", toolName)
	switch outcome {
	case hitl.Rejected:
		code = CodeRejected
		errCode = "approval_rejected"
		message = fmt.Sprintf("the user rejected tool %q", toolName)
	case hitl.Cancelled:
		code = CodeCancelled
		errCode = "approval_cancelled"
		message = fmt.Sprintf("approval for tool %q was cancelled", toolName)
	case hitl.Unavailable:
		code = CodeUnavailable
		errCode = "approval_unavailable"
		message = fmt.Sprintf("tool %q requires approval, but no approval channel is available", toolName)
	}
	payload := struct {
		Error    string `json:"error"`
		Code     string `json:"code"`
		Message  string `json:"message"`
		ToolName string `json:"tool_name,omitempty"`
		CallID   string `json:"call_id,omitempty"`
	}{Error: errCode, Code: code, Message: message, ToolName: toolName, CallID: callID}
	data, err := json.Marshal(payload)
	if err != nil {
		return &refusalResult{text: message}
	}
	return &refusalResult{text: string(data)}
}

func textToolResult(text string) *schema.ToolResult {
	return &schema.ToolResult{Parts: []schema.ToolOutputPart{{Type: schema.ToolPartTypeText, Text: text}}}
}

// WrapInvokableToolCall gates synchronous InvokableTool calls.
func (c *Component) WrapInvokableToolCall(_ context.Context, endpoint adk.InvokableToolCallEndpoint, tCtx *adk.ToolContext) (adk.InvokableToolCallEndpoint, error) {
	if c == nil || !c.initialized {
		return nil, errors.New("approval: Component is not initialized")
	}
	return func(ctx context.Context, arguments string, opts ...tool.Option) (string, error) {
		refusal, err := c.authorize(ctx, tCtx, arguments)
		if err != nil {
			return "", err
		}
		if refusal != nil {
			return refusal.text, nil
		}
		return endpoint(ctx, arguments, opts...)
	}, nil
}

// WrapStreamableToolCall gates StreamableTool calls.
func (c *Component) WrapStreamableToolCall(_ context.Context, endpoint adk.StreamableToolCallEndpoint, tCtx *adk.ToolContext) (adk.StreamableToolCallEndpoint, error) {
	if c == nil || !c.initialized {
		return nil, errors.New("approval: Component is not initialized")
	}
	return func(ctx context.Context, arguments string, opts ...tool.Option) (*schema.StreamReader[string], error) {
		refusal, err := c.authorize(ctx, tCtx, arguments)
		if err != nil {
			return nil, err
		}
		if refusal != nil {
			return schema.StreamReaderFromArray([]string{refusal.text}), nil
		}
		return endpoint(ctx, arguments, opts...)
	}, nil
}

// WrapEnhancedInvokableToolCall gates EnhancedInvokableTool calls.
func (c *Component) WrapEnhancedInvokableToolCall(_ context.Context, endpoint adk.EnhancedInvokableToolCallEndpoint, tCtx *adk.ToolContext) (adk.EnhancedInvokableToolCallEndpoint, error) {
	if c == nil || !c.initialized {
		return nil, errors.New("approval: Component is not initialized")
	}
	return func(ctx context.Context, arguments *schema.ToolArgument, opts ...tool.Option) (*schema.ToolResult, error) {
		raw := ""
		if arguments != nil {
			raw = arguments.Text
		}
		refusal, err := c.authorize(ctx, tCtx, raw)
		if err != nil {
			return nil, err
		}
		if refusal != nil {
			return textToolResult(refusal.text), nil
		}
		return endpoint(ctx, arguments, opts...)
	}, nil
}

// WrapEnhancedStreamableToolCall gates EnhancedStreamableTool calls.
func (c *Component) WrapEnhancedStreamableToolCall(_ context.Context, endpoint adk.EnhancedStreamableToolCallEndpoint, tCtx *adk.ToolContext) (adk.EnhancedStreamableToolCallEndpoint, error) {
	if c == nil || !c.initialized {
		return nil, errors.New("approval: Component is not initialized")
	}
	return func(ctx context.Context, arguments *schema.ToolArgument, opts ...tool.Option) (*schema.StreamReader[*schema.ToolResult], error) {
		raw := ""
		if arguments != nil {
			raw = arguments.Text
		}
		refusal, err := c.authorize(ctx, tCtx, raw)
		if err != nil {
			return nil, err
		}
		if refusal != nil {
			return schema.StreamReaderFromArray([]*schema.ToolResult{textToolResult(refusal.text)}), nil
		}
		return endpoint(ctx, arguments, opts...)
	}, nil
}

var _ adk.TypedChatModelAgentMiddleware[*schema.AgenticMessage] = (*Component)(nil)
