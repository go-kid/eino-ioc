package callback_test

import (
	"bytes"
	"context"
	"errors"
	"reflect"
	"testing"

	"github.com/cloudwego/eino/schema"
	"github.com/go-kid/eino-ioc/callback"
	"github.com/go-kid/eino-ioc/kernel"
	"github.com/go-kid/eino-ioc/stream"
)

type funcRuntime func(context.Context, *kernel.Request, kernel.EmitFunc) error

func (f funcRuntime) Run(ctx context.Context, req *kernel.Request, emit kernel.EmitFunc) error {
	return f(ctx, req, emit)
}

func blockMessage(blocks ...*schema.ContentBlock) kernel.Event {
	return kernel.Event{
		Type:      kernel.EventMessage,
		AgentName: "agent-1",
		Role:      schema.AgenticRoleTypeAssistant,
		Message:   &schema.AgenticMessage{Role: schema.AgenticRoleTypeAssistant, ContentBlocks: blocks},
	}
}

func runFixture(emitErr *error) kernel.Runtime {
	return funcRuntime(func(_ context.Context, _ *kernel.Request, emit kernel.EmitFunc) error {
		steps := []kernel.Event{
			blockMessage(schema.NewContentBlock(&schema.AssistantGenText{Text: "Hel"})),
			blockMessage(schema.NewContentBlock(&schema.Reasoning{Text: "think"})),
			blockMessage(schema.NewContentBlock(&schema.FunctionToolCall{CallID: "c1", Name: "add", Arguments: "{}"})),
			blockMessage(schema.NewContentBlock(&schema.FunctionToolResult{
				CallID: "c1", Name: "add",
				Content: []*schema.FunctionToolResultContentBlock{{Text: &schema.UserInputText{Text: "3"}}},
			})),
			blockMessage(schema.NewContentBlock(&schema.AssistantGenText{Text: "lo"})),
			{Type: kernel.EventDone, Usage: &schema.TokenUsage{TotalTokens: 9}},
		}
		for _, ev := range steps {
			if err := emit(ev); err != nil {
				if emitErr != nil {
					*emitErr = err
				}
				return err
			}
		}
		return nil
	})
}

func TestCallbackRunDispatchesHandlersInOrder(t *testing.T) {
	var log []string
	var buf bytes.Buffer
	res, err := callback.Run(context.Background(), runFixture(nil), &kernel.Request{}, callback.Handlers{
		OnStart: func(context.Context, *kernel.Request) error { log = append(log, "start"); return nil },
		OnStreamingText: func(_ context.Context, delta string) error {
			log = append(log, "text:"+delta)
			_, err := buf.WriteString(delta)
			return err
		},
		OnReasoning: func(_ context.Context, delta string) error { log = append(log, "reasoning:"+delta); return nil },
		OnToolCall: func(_ context.Context, call stream.ToolCall) error {
			log = append(log, "call:"+call.Name+":"+call.Arguments)
			return nil
		},
		OnToolResult: func(_ context.Context, result stream.ToolResult) error {
			log = append(log, "result:"+result.Name+":"+result.Text)
			return nil
		},
		OnDone: func(_ context.Context, usage *schema.TokenUsage) error { log = append(log, "done:9"); return nil },
	})
	if err != nil {
		t.Fatalf("Run: %v", err)
	}
	if buf.String() != "Hello" || res.Text != "Hello" {
		t.Fatalf("text = %q result=%q", buf.String(), res.Text)
	}
	want := []string{"start", "text:Hel", "reasoning:think", "call:add:{}", "result:add:3", "text:lo", "done:9"}
	if !reflect.DeepEqual(log, want) {
		t.Fatalf("log = %v, want %v", log, want)
	}
}

func TestCallbackErrorStopsRuntime(t *testing.T) {
	sentinel := errors.New("write failed")
	writeErr := error(nil)
	var seen []string
	res, err := callback.Run(context.Background(), runFixture(&writeErr), &kernel.Request{}, callback.Handlers{
		OnStreamingText: func(_ context.Context, delta string) error {
			seen = append(seen, delta)
			return sentinel
		},
		OnReasoning: func(context.Context, string) error { t.Fatal("reasoning must not be called after stop"); return nil },
		OnDone: func(context.Context, *schema.TokenUsage) error {
			t.Fatal("done must not be called after stop")
			return nil
		},
	})
	if !errors.Is(err, sentinel) {
		t.Fatalf("err = %v", err)
	}
	if !errors.Is(writeErr, sentinel) {
		t.Fatalf("runtime did not receive callback error: %v", writeErr)
	}
	if res == nil || res.Text != "Hel" {
		t.Fatalf("partial result = %+v", res)
	}
	if !reflect.DeepEqual(seen, []string{"Hel"}) {
		t.Fatalf("seen = %v", seen)
	}
}

func TestCallbackOnStartErrorStopsBeforeRuntime(t *testing.T) {
	sentinel := errors.New("nope")
	called := false
	rt := funcRuntime(func(context.Context, *kernel.Request, kernel.EmitFunc) error {
		called = true
		return nil
	})
	_, err := callback.Run(context.Background(), rt, &kernel.Request{}, callback.Handlers{
		OnStart: func(context.Context, *kernel.Request) error { return sentinel },
	})
	if !errors.Is(err, sentinel) || called {
		t.Fatalf("err=%v called=%v", err, called)
	}
}
