package adkruntime_test

import (
	"context"
	"strings"
	"testing"

	"github.com/cloudwego/eino/adk"
	"github.com/cloudwego/eino/components/model"
	"github.com/cloudwego/eino/schema"

	"github.com/go-kid/eino-ioc/adkruntime"
	"github.com/go-kid/eino-ioc/kernel"
)

type stubChat struct {
	text  string
	parts []string
}

func (s *stubChat) Generate(_ context.Context, _ []*schema.Message, _ ...model.Option) (*schema.Message, error) {
	return &schema.Message{
		Role:    schema.Assistant,
		Content: s.text,
		ResponseMeta: &schema.ResponseMeta{FinishReason: "stop", Usage: &schema.TokenUsage{
			PromptTokens: 10, CompletionTokens: 5, TotalTokens: 15,
		}},
	}, nil
}

func (s *stubChat) Stream(_ context.Context, _ []*schema.Message, _ ...model.Option) (*schema.StreamReader[*schema.Message], error) {
	chunks := make([]*schema.Message, 0, len(s.parts)+1)
	for _, p := range s.parts {
		chunks = append(chunks, &schema.Message{Role: schema.Assistant, Content: p})
	}
	chunks = append(chunks, &schema.Message{
		Role: schema.Assistant,
		ResponseMeta: &schema.ResponseMeta{FinishReason: "stop", Usage: &schema.TokenUsage{
			PromptTokens: 10, CompletionTokens: 5, TotalTokens: 15,
		}},
	})
	return schema.StreamReaderFromArray(chunks), nil
}

func newADKRuntime(t *testing.T, streaming bool, chat *stubChat) *adkruntime.Runtime {
	t.Helper()
	ctx := context.Background()
	ag, err := adk.NewChatModelAgent(ctx, &adk.ChatModelAgentConfig{
		Name:        "stub-agent",
		Description: "stub",
		Instruction: "answer briefly",
		Model:       chat,
	})
	if err != nil {
		t.Fatalf("NewChatModelAgent: %v", err)
	}
	rt, err := adkruntime.New(ctx, &adkruntime.Config{Agent: ag, EnableStreaming: streaming})
	if err != nil {
		t.Fatalf("adkruntime.New: %v", err)
	}
	return rt
}

func TestRunMapsADKMessagesToKernelEvents(t *testing.T) {
	rt := newADKRuntime(t, false, &stubChat{text: "stub reply"})
	var events []kernel.Event
	err := rt.Run(context.Background(), &kernel.Request{
		Messages: []*schema.Message{schema.UserMessage("hi")},
	}, func(ev kernel.Event) error {
		events = append(events, ev)
		return nil
	})
	if err != nil {
		t.Fatalf("Run: %v", err)
	}
	if len(events) == 0 || events[len(events)-1].Type != kernel.EventDone {
		t.Fatalf("events missing final done: %+v", events)
	}
	var reply strings.Builder
	for _, ev := range events {
		if ev.Type == kernel.EventMessage && ev.Message != nil && ev.Role == schema.Assistant {
			reply.WriteString(ev.Message.Content)
		}
	}
	if reply.String() != "stub reply" {
		t.Fatalf("assistant reply = %q, events=%+v", reply.String(), events)
	}
	if events[len(events)-1].Usage == nil || events[len(events)-1].Usage.TotalTokens != 15 {
		t.Fatalf("final usage = %+v", events[len(events)-1].Usage)
	}
}

func TestRunStreamsChunksThroughKernelEvents(t *testing.T) {
	rt := newADKRuntime(t, true, &stubChat{parts: []string{"hel", "lo "}})
	var events []kernel.Event
	err := rt.Run(context.Background(), &kernel.Request{
		Stream:   true,
		Messages: []*schema.Message{schema.UserMessage("hi")},
	}, func(ev kernel.Event) error {
		events = append(events, ev)
		return nil
	})
	if err != nil {
		t.Fatalf("Run: %v", err)
	}
	var reply strings.Builder
	for _, ev := range events {
		if ev.Type == kernel.EventMessage && ev.Message != nil && ev.Role == schema.Assistant {
			reply.WriteString(ev.Message.Content)
		}
	}
	if reply.String() != "hello " {
		t.Fatalf("streamed = %q, events=%+v", reply.String(), events)
	}
	if events[len(events)-1].Type != kernel.EventDone || events[len(events)-1].Usage == nil {
		t.Fatalf("final event = %+v", events[len(events)-1])
	}
}

func TestRunRejectsEmptyRequest(t *testing.T) {
	rt := newADKRuntime(t, false, &stubChat{text: "x"})
	if err := rt.Run(context.Background(), &kernel.Request{}, func(kernel.Event) error { return nil }); err == nil {
		t.Fatal("expected error for empty messages")
	}
}
