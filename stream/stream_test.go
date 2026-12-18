package stream_test

import (
	"context"
	"errors"
	"reflect"
	"testing"

	"github.com/cloudwego/eino/schema"
	"github.com/go-kid/eino-ioc/kernel"
	"github.com/go-kid/eino-ioc/stream"
)

type funcRuntime func(context.Context, *kernel.Request, kernel.EmitFunc) error

func (f funcRuntime) Run(ctx context.Context, req *kernel.Request, emit kernel.EmitFunc) error {
	return f(ctx, req, emit)
}

func textBlock(s string) *schema.ContentBlock {
	return schema.NewContentBlock(&schema.AssistantGenText{Text: s})
}

func reasoningBlock(s string) *schema.ContentBlock {
	return schema.NewContentBlock(&schema.Reasoning{Text: s})
}

func toolCallBlock(id, name, args string) *schema.ContentBlock {
	return schema.NewContentBlock(&schema.FunctionToolCall{CallID: id, Name: name, Arguments: args})
}

func toolResultBlock(id, name, text string) *schema.ContentBlock {
	return schema.NewContentBlock(&schema.FunctionToolResult{
		CallID: id,
		Name:   name,
		Content: []*schema.FunctionToolResultContentBlock{{
			Text: &schema.UserInputText{Text: text},
		}},
	})
}

func messageEvent(role schema.AgenticRoleType, blocks ...*schema.ContentBlock) kernel.Event {
	return kernel.Event{
		Type:      kernel.EventMessage,
		AgentName: "agent-1",
		Role:      role,
		Message:   &schema.AgenticMessage{Role: role, ContentBlocks: blocks},
	}
}

func TestNormalizeClassifiesContentBlocks(t *testing.T) {
	ev := messageEvent(schema.AgenticRoleTypeAssistant,
		toolCallBlock("call-1", "add", "{\"a\":1}"),
		reasoningBlock("thinking"),
		textBlock("answer"),
		toolResultBlock("call-1", "add", "3"),
	)
	ev.Role = "" // fallback to Message.Role
	got := stream.Normalize(ev)
	if len(got) != 4 {
		t.Fatalf("normalized %d events, want 4: %+v", len(got), got)
	}
	if got[0].Kind != stream.KindToolCall || got[0].ToolCall == nil || got[0].ToolCall.Name != "add" || got[0].ToolCall.Arguments != "{\"a\":1}" {
		t.Fatalf("tool call event = %+v", got[0])
	}
	if got[1].Kind != stream.KindReasoning || got[1].Reasoning != "thinking" {
		t.Fatalf("reasoning event = %+v", got[1])
	}
	if got[2].Kind != stream.KindText || got[2].Text != "answer" {
		t.Fatalf("text event = %+v", got[2])
	}
	if got[3].Kind != stream.KindToolResult || got[3].ToolResult == nil || got[3].ToolResult.Text != "3" || got[3].ToolResult.CallID != "call-1" {
		t.Fatalf("tool result event = %+v", got[3])
	}
	if got[0].Role != schema.AgenticRoleTypeAssistant || got[0].AgentName != "agent-1" {
		t.Fatalf("role/agent not propagated: %+v", got[0])
	}
	if got[0].Raw.Type != kernel.EventMessage {
		t.Fatalf("raw event not preserved: %+v", got[0].Raw)
	}
}

func TestNormalizeDone(t *testing.T) {
	usage := &schema.TokenUsage{TotalTokens: 7}
	got := stream.Normalize(kernel.Event{Type: kernel.EventDone, Usage: usage})
	if len(got) != 1 || got[0].Kind != stream.KindDone || got[0].Usage != usage {
		t.Fatalf("done event = %+v", got)
	}
}

func TestStreamRunCollectsResultAndStopsOnCallbackError(t *testing.T) {
	sentinel := errors.New("sink failed")
	usage := &schema.TokenUsage{TotalTokens: 7}
	rt := funcRuntime(func(_ context.Context, _ *kernel.Request, emit kernel.EmitFunc) error {
		steps := []kernel.Event{
			messageEvent(schema.AgenticRoleTypeAssistant, textBlock("Hel"), reasoningBlock("th")),
			messageEvent(schema.AgenticRoleTypeAssistant, textBlock("lo")),
			messageEvent(schema.AgenticRoleTypeAssistant, toolCallBlock("call-1", "add", "{}")),
			messageEvent(schema.AgenticRoleTypeAssistant, toolResultBlock("call-1", "add", "3")),
			{Type: kernel.EventDone, Usage: usage},
		}
		for _, ev := range steps {
			if err := emit(ev); err != nil {
				return err
			}
		}
		return nil
	})
	var kinds []stream.Kind
	res, err := stream.Run(context.Background(), rt, &kernel.Request{}, func(_ context.Context, ev stream.Event) error {
		kinds = append(kinds, ev.Kind)
		if len(kinds) == 1 {
			return sentinel
		}
		return nil
	})
	if !errors.Is(err, sentinel) {
		t.Fatalf("err = %v, want sentinel", err)
	}
	if res == nil || res.Text != "Hel" {
		t.Fatalf("partial result = %+v", res)
	}
	if !reflect.DeepEqual(kinds, []stream.Kind{stream.KindText}) {
		t.Fatalf("kinds = %v", kinds)
	}

	kinds = nil
	res, err = stream.Run(context.Background(), rt, &kernel.Request{}, func(_ context.Context, ev stream.Event) error {
		kinds = append(kinds, ev.Kind)
		return nil
	})
	if err != nil {
		t.Fatalf("Run: %v", err)
	}
	if res.Text != "Hello" || res.Reasoning != "th" || len(res.ToolCalls) != 1 || len(res.ToolResults) != 1 {
		t.Fatalf("result = %+v", res)
	}
	if res.ToolCalls[0].Name != "add" || res.ToolResults[0].Text != "3" {
		t.Fatalf("tools = %+v / %+v", res.ToolCalls, res.ToolResults)
	}
	if len(res.Messages) != 4 || res.Usage == nil || res.Usage.TotalTokens != 7 {
		t.Fatalf("messages=%d usage=%+v", len(res.Messages), res.Usage)
	}
	wantKinds := []stream.Kind{stream.KindText, stream.KindReasoning, stream.KindText, stream.KindToolCall, stream.KindToolResult, stream.KindDone}
	if !reflect.DeepEqual(kinds, wantKinds) {
		t.Fatalf("kinds = %v, want %v", kinds, wantKinds)
	}
}
