// Package stream is the typed convenience layer above kernel's raw event stream.
//
// kernel.Event carries raw *schema.AgenticMessage values. Normalize classifies
// their ContentBlocks into small business-facing events (text, reasoning, tool
// call, tool result, done); Run executes a kernel.Runtime and accumulates a
// Result. It is an opt-in layer: hard-core consumers can keep using
// kernel.Runtime.Run and raw kernel.Event values directly.
package stream

import (
	"context"
	"strings"

	"github.com/cloudwego/eino/schema"
	"github.com/go-kid/eino-ioc/kernel"
)

// Kind classifies a normalized stream event.
type Kind string

const (
	// KindText is assistant generated text (a full text block or a stream delta).
	KindText Kind = "text"
	// KindReasoning is model reasoning/thinking text.
	KindReasoning Kind = "reasoning"
	// KindToolCall is one function tool call requested by the model.
	KindToolCall Kind = "tool_call"
	// KindToolResult is one function tool result produced by the runtime.
	KindToolResult Kind = "tool_result"
	// KindDone marks the end of a successful run and carries the final usage.
	KindDone Kind = "done"
)

// ToolCall is the normalized view of a schema.FunctionToolCall content block.
type ToolCall struct {
	CallID    string
	Name      string
	Arguments string
}

// ToolResult is the normalized view of a schema.FunctionToolResult content
// block. Text concatenates textual result content; Raw keeps the full block for
// multimodal or provider-specific access.
type ToolResult struct {
	CallID string
	Name   string
	Text   string
	Raw    *schema.FunctionToolResult
}

// Event is a classified event derived from one raw kernel.Event. Raw is always
// populated so callers can fall back to kernel-level data.
type Event struct {
	Kind       Kind
	AgentName  string
	Role       schema.AgenticRoleType
	Text       string
	Reasoning  string
	ToolCall   *ToolCall
	ToolResult *ToolResult
	Usage      *schema.TokenUsage
	Raw        kernel.Event
}

// Result is the accumulated output of one stream.Run call.
type Result struct {
	// Text is all assistant text fragments concatenated in arrival order.
	Text string
	// Reasoning is all reasoning fragments concatenated in arrival order.
	Reasoning string
	// ToolCalls are tool calls in arrival order.
	ToolCalls []ToolCall
	// ToolResults are tool results in arrival order.
	ToolResults []ToolResult
	// Messages are the raw *schema.AgenticMessage values emitted by the runtime.
	Messages []*schema.AgenticMessage
	// Usage is the last usage reported by a message or by EventDone.
	Usage *schema.TokenUsage
}

// Normalize turns one raw kernel.Event into zero or more typed events.
// An EventMessage produces one event per recognized ContentBlock:
// AssistantGenText -> KindText, Reasoning -> KindReasoning,
// FunctionToolCall -> KindToolCall, FunctionToolResult -> KindToolResult.
// EventDone produces KindDone. Other content block kinds are left to the raw
// kernel layer. An empty raw EventDone is still emitted.
func Normalize(ev kernel.Event) []Event {
	if ev.Type == kernel.EventDone {
		return []Event{{Kind: KindDone, Usage: ev.Usage, Raw: ev}}
	}
	if ev.Type != kernel.EventMessage || ev.Message == nil || ev.Internal {
		return nil
	}
	role := ev.Role
	if role == "" {
		role = ev.Message.Role
	}
	out := make([]Event, 0, len(ev.Message.ContentBlocks))
	for _, block := range ev.Message.ContentBlocks {
		if block == nil {
			continue
		}
		switch {
		case block.AssistantGenText != nil:
			out = append(out, Event{
				Kind:      KindText,
				AgentName: ev.AgentName,
				Role:      role,
				Text:      block.AssistantGenText.Text,
				Raw:       ev,
			})
		case block.Reasoning != nil:
			out = append(out, Event{
				Kind:      KindReasoning,
				AgentName: ev.AgentName,
				Role:      role,
				Reasoning: block.Reasoning.Text,
				Raw:       ev,
			})
		case block.FunctionToolCall != nil:
			call := block.FunctionToolCall
			out = append(out, Event{
				Kind:      KindToolCall,
				AgentName: ev.AgentName,
				Role:      role,
				ToolCall: &ToolCall{
					CallID:    call.CallID,
					Name:      call.Name,
					Arguments: call.Arguments,
				},
				Raw: ev,
			})
		case block.FunctionToolResult != nil:
			out = append(out, Event{
				Kind:       KindToolResult,
				AgentName:  ev.AgentName,
				Role:       role,
				ToolResult: normalizeToolResult(block.FunctionToolResult),
				Raw:        ev,
			})
		}
	}
	return out
}

func normalizeToolResult(r *schema.FunctionToolResult) *ToolResult {
	if r == nil {
		return nil
	}
	out := &ToolResult{CallID: r.CallID, Name: r.Name, Raw: r}
	var text strings.Builder
	for _, block := range r.Content {
		if block != nil && block.Text != nil {
			text.WriteString(block.Text.Text)
		}
	}
	out.Text = text.String()
	return out
}

// Run executes req on rt, classifies every raw event, invokes onEvent (when
// non-nil) for each typed event, and returns the accumulated Result. Returning
// an error from onEvent stops the run. A partial Result is returned together
// with a non-nil error, so callers can still inspect text produced so far.
//
// Run does not load/save history, decorate the runtime, or write a transport
// response; compose it with kernel.RuntimePlugin, observer.Plugin or a
// channel/callback adapter as needed.
func Run(ctx context.Context, rt kernel.Runtime, req *kernel.Request, onEvent func(context.Context, Event) error) (*Result, error) {
	result := &Result{}
	err := rt.Run(ctx, req, func(ev kernel.Event) error {
		if ev.Type == kernel.EventMessage && ev.Message != nil {
			if !ev.Internal {
				result.Messages = append(result.Messages, ev.Message)
			}
			if ev.Message.ResponseMeta != nil && ev.Message.ResponseMeta.TokenUsage != nil {
				result.Usage = ev.Message.ResponseMeta.TokenUsage
			}
		}
		for _, typed := range Normalize(ev) {
			result.add(typed)
			if onEvent != nil {
				if err := onEvent(ctx, typed); err != nil {
					return err
				}
			}
		}
		return nil
	})
	return result, err
}

func (r *Result) add(ev Event) {
	switch ev.Kind {
	case KindText:
		r.Text += ev.Text
	case KindReasoning:
		r.Reasoning += ev.Reasoning
	case KindToolCall:
		if ev.ToolCall != nil {
			r.ToolCalls = append(r.ToolCalls, *ev.ToolCall)
		}
	case KindToolResult:
		if ev.ToolResult != nil {
			r.ToolResults = append(r.ToolResults, *ev.ToolResult)
		}
	case KindDone:
		r.Usage = ev.Usage
	}
}
