package session_test

import (
	"context"
	"strings"
	"testing"

	"github.com/cloudwego/eino/schema"
	"github.com/go-kid/eino-ioc/kernel"
	"github.com/go-kid/eino-ioc/session"
)

func assistantMessage(text string) *schema.AgenticMessage {
	return &schema.AgenticMessage{
		Role:          schema.AgenticRoleTypeAssistant,
		ContentBlocks: []*schema.ContentBlock{schema.NewContentBlock(&schema.AssistantGenText{Text: text})},
	}
}

func anyText(msg *schema.AgenticMessage) string {
	if msg == nil {
		return ""
	}
	var b strings.Builder
	for _, block := range msg.ContentBlocks {
		if block == nil {
			continue
		}
		if block.AssistantGenText != nil {
			b.WriteString(block.AssistantGenText.Text)
		}
		if block.UserInputText != nil {
			b.WriteString(block.UserInputText.Text)
		}
	}
	return b.String()
}

type funcRuntime func(context.Context, *kernel.Request, kernel.EmitFunc) error

func (f funcRuntime) Run(ctx context.Context, req *kernel.Request, emit kernel.EmitFunc) error {
	return f(ctx, req, emit)
}

type funcCompactor func(context.Context, []*schema.AgenticMessage) ([]*schema.AgenticMessage, error)

func (f funcCompactor) Compact(ctx context.Context, msgs []*schema.AgenticMessage) ([]*schema.AgenticMessage, error) {
	return f(ctx, msgs)
}

func TestPluginLoadsHistoryAndPersistsTurn(t *testing.T) {
	ctx := context.Background()
	store := session.NewInMemoryStore()
	if err := store.AppendEvents(ctx, "s1", []*kernel.SessionEvent{
		event("seed-1", "old question"),
		{EventID: "seed-2", Kind: kernel.SessionEventMessage, Message: assistantMessage("old answer")},
	}); err != nil {
		t.Fatal(err)
	}

	var seen []*schema.AgenticMessage
	inner := funcRuntime(func(_ context.Context, req *kernel.Request, emit kernel.EmitFunc) error {
		seen = append(seen, req.Messages...)
		if err := emit(kernel.Event{Type: kernel.EventMessage, AgentName: "agent", Role: schema.AgenticRoleTypeAssistant, Message: assistantMessage("new answer")}); err != nil {
			return err
		}
		return emit(kernel.Event{Type: kernel.EventDone})
	})
	rt := (&session.Plugin{Store: store}).Wrap(inner)
	var events []kernel.Event
	req := &kernel.Request{SessionID: "s1", Messages: []*schema.AgenticMessage{schema.UserAgenticMessage("new question")}}
	if err := rt.Run(ctx, req, func(ev kernel.Event) error { events = append(events, ev); return nil }); err != nil {
		t.Fatalf("Run: %v", err)
	}
	if len(req.Messages) != 1 {
		t.Fatalf("caller request was mutated: %d messages", len(req.Messages))
	}
	if len(seen) != 3 || anyText(seen[0]) != "old question" || anyText(seen[1]) != "old answer" || anyText(seen[2]) != "new question" {
		t.Fatalf("runtime saw %d messages: %q", len(seen), texts(seen))
	}
	if len(events) != 2 {
		t.Fatalf("caller events = %d, want 2", len(events))
	}
	history, err := session.LoadMessages(ctx, store, "s1")
	if err != nil {
		t.Fatal(err)
	}
	if len(history) != 4 || anyText(history[2]) != "new question" || anyText(history[3]) != "new answer" {
		t.Fatalf("history = %q", texts(history))
	}
	res, err := store.LoadEvents(ctx, "s1", nil)
	if err != nil {
		t.Fatal(err)
	}
	if len(res.Events) != 4 {
		t.Fatalf("events = %d, want 4", len(res.Events))
	}
	turnID := res.Events[2].TurnID
	if turnID == "" || res.Events[3].TurnID != turnID || res.Events[2].EventID == "" || res.Events[3].EventID == "" {
		t.Fatalf("new events missing turn/event ids: %+v %+v", res.Events[2], res.Events[3])
	}
}

func texts(msgs []*schema.AgenticMessage) []string {
	out := make([]string, len(msgs))
	for i, m := range msgs {
		out[i] = anyText(m)
	}
	return out
}

func TestPluginAggregatesStreamChunksForHistory(t *testing.T) {
	ctx := context.Background()
	store := session.NewInMemoryStore()
	inner := funcRuntime(func(_ context.Context, _ *kernel.Request, emit kernel.EmitFunc) error {
		steps := []kernel.Event{
			{Type: kernel.EventMessage, AgentName: "agent", Role: schema.AgenticRoleTypeAssistant, StreamID: "stream-1", Message: assistantMessage("hel")},
			{Type: kernel.EventMessage, AgentName: "agent", Role: schema.AgenticRoleTypeAssistant, StreamID: "stream-1", Message: assistantMessage("lo")},
			{Type: kernel.EventMessage, AgentName: "agent", Role: schema.AgenticRoleTypeAssistant, StreamID: "stream-1", Message: &schema.AgenticMessage{
				Role:         schema.AgenticRoleTypeAssistant,
				ResponseMeta: &schema.AgenticResponseMeta{TokenUsage: &schema.TokenUsage{TotalTokens: 5}},
			}},
			{Type: kernel.EventDone, Usage: &schema.TokenUsage{TotalTokens: 5}},
		}
		for _, ev := range steps {
			if err := emit(ev); err != nil {
				return err
			}
		}
		return nil
	})
	rt := (&session.Plugin{Store: store}).Wrap(inner)
	if err := rt.Run(ctx, &kernel.Request{SessionID: "s1", Messages: []*schema.AgenticMessage{schema.UserAgenticMessage("hi")}}, func(kernel.Event) error { return nil }); err != nil {
		t.Fatalf("Run: %v", err)
	}
	history, err := session.LoadMessages(ctx, store, "s1")
	if err != nil {
		t.Fatal(err)
	}
	if len(history) != 2 || anyText(history[1]) != "hello" {
		t.Fatalf("history = %q", texts(history))
	}
	if history[1].ResponseMeta == nil || history[1].ResponseMeta.TokenUsage == nil || history[1].ResponseMeta.TokenUsage.TotalTokens != 5 {
		t.Fatalf("aggregated usage = %+v", history[1].ResponseMeta)
	}
}

func TestPluginCompactorReplacesHistory(t *testing.T) {
	ctx := context.Background()
	store := session.NewInMemoryStore()
	if err := store.AppendEvents(ctx, "s1", []*kernel.SessionEvent{
		event("seed-1", "old 1"),
		event("seed-2", "old 2"),
	}); err != nil {
		t.Fatal(err)
	}
	var compactedInput []string
	compactor := funcCompactor(func(_ context.Context, msgs []*schema.AgenticMessage) ([]*schema.AgenticMessage, error) {
		compactedInput = texts(msgs)
		return []*schema.AgenticMessage{schema.UserAgenticMessage("compacted history")}, nil
	})
	inner := funcRuntime(func(_ context.Context, _ *kernel.Request, emit kernel.EmitFunc) error {
		if err := emit(kernel.Event{Type: kernel.EventMessage, AgentName: "agent", Role: schema.AgenticRoleTypeAssistant, Message: assistantMessage("answer")}); err != nil {
			return err
		}
		return emit(kernel.Event{Type: kernel.EventDone})
	})
	rt := (&session.Plugin{Store: store, Compactor: compactor}).Wrap(inner)
	if err := rt.Run(ctx, &kernel.Request{SessionID: "s1", Messages: []*schema.AgenticMessage{schema.UserAgenticMessage("new question")}}, func(kernel.Event) error { return nil }); err != nil {
		t.Fatalf("Run: %v", err)
	}
	if len(compactedInput) != 3 || compactedInput[2] != "new question" {
		t.Fatalf("compactor input = %q", compactedInput)
	}
	history, err := session.LoadMessages(ctx, store, "s1")
	if err != nil {
		t.Fatal(err)
	}
	if len(history) != 2 || anyText(history[0]) != "compacted history" || anyText(history[1]) != "answer" {
		t.Fatalf("history after compaction = %q", texts(history))
	}
	res, err := store.LoadEvents(ctx, "s1", nil)
	if err != nil {
		t.Fatal(err)
	}
	if len(res.Events) != 4 || res.Events[2].Kind != kernel.SessionEventMessagesReplaced {
		t.Fatalf("events = %+v", res.Events)
	}
}

func TestSessionPluginPassThroughWithoutStoreOrSessionID(t *testing.T) {
	ctx := context.Background()
	calls := 0
	inner := funcRuntime(func(_ context.Context, req *kernel.Request, _ kernel.EmitFunc) error {
		calls++
		if len(req.Messages) != 1 {
			t.Fatalf("messages = %d", len(req.Messages))
		}
		return nil
	})
	if err := (&session.Plugin{}).Wrap(inner).Run(ctx, &kernel.Request{SessionID: "s1", Messages: []*schema.AgenticMessage{schema.UserAgenticMessage("x")}}, func(kernel.Event) error { return nil }); err != nil {
		t.Fatal(err)
	}
	store := session.NewInMemoryStore()
	if err := (&session.Plugin{Store: store}).Wrap(inner).Run(ctx, &kernel.Request{Messages: []*schema.AgenticMessage{schema.UserAgenticMessage("x")}}, func(kernel.Event) error { return nil }); err != nil {
		t.Fatal(err)
	}
	if calls != 2 {
		t.Fatalf("inner calls = %d, want 2", calls)
	}
	res, err := store.LoadEvents(ctx, "s1", nil)
	if err != nil {
		t.Fatal(err)
	}
	if len(res.Events) != 0 {
		t.Fatalf("pass-through wrote events: %+v", res.Events)
	}
}

type pagedStore struct {
	*session.InMemoryStore
	pageSize int
}

func (p *pagedStore) LoadEvents(ctx context.Context, sessionID string, req *kernel.LoadSessionEventsRequest) (*kernel.LoadSessionEventsResult, error) {
	cp := &kernel.LoadSessionEventsRequest{}
	if req != nil {
		*cp = *req
	}
	if cp.Limit == 0 || cp.Limit > p.pageSize {
		cp.Limit = p.pageSize
	}
	return p.InMemoryStore.LoadEvents(ctx, sessionID, cp)
}

func TestLoadMessagesFollowsNextCursor(t *testing.T) {
	ctx := context.Background()
	base := session.NewInMemoryStore()
	for i := 0; i < 5; i++ {
		if err := base.AppendEvents(ctx, "s1", []*kernel.SessionEvent{event(string(rune('a'+i)), string(rune('0'+i)))}); err != nil {
			t.Fatal(err)
		}
	}
	msgs, err := session.LoadMessages(ctx, &pagedStore{InMemoryStore: base, pageSize: 2}, "s1")
	if err != nil {
		t.Fatal(err)
	}
	if len(msgs) != 5 {
		t.Fatalf("loaded %d messages, want 5", len(msgs))
	}
}

func TestReplaceHistoryFromInLoopMiddleware(t *testing.T) {
	ctx := context.Background()
	if err := session.ReplaceHistory(ctx, nil); err != session.ErrNoSessionRun {
		t.Fatalf("ReplaceHistory outside session run = %v, want ErrNoSessionRun", err)
	}
	store := session.NewInMemoryStore()
	replacement := []*schema.AgenticMessage{schema.UserAgenticMessage("compacted history")}
	inner := funcRuntime(func(ctx context.Context, _ *kernel.Request, emit kernel.EmitFunc) error {
		if err := emit(kernel.Event{Type: kernel.EventMessage, AgentName: "agent", Role: schema.AgenticRoleTypeAssistant, Message: assistantMessage("pre-compaction")}); err != nil {
			return err
		}
		if err := emit(kernel.Event{Type: kernel.EventMessage, AgentName: "agent", Role: schema.AgenticRoleTypeAssistant, Message: assistantMessage("internal-before"), Internal: true}); err != nil {
			return err
		}
		if err := session.ReplaceHistory(ctx, replacement); err != nil {
			return err
		}
		// Internal events arriving after the replacement must be ignored as well;
		// Eino may emit tool results after the next model call has already started.
		if err := emit(kernel.Event{Type: kernel.EventMessage, AgentName: "agent", Role: schema.AgenticRoleTypeAssistant, Message: assistantMessage("internal-after"), Internal: true}); err != nil {
			return err
		}
		if err := emit(kernel.Event{Type: kernel.EventMessage, AgentName: "agent", Role: schema.AgenticRoleTypeAssistant, Message: assistantMessage("post-compaction")}); err != nil {
			return err
		}
		return emit(kernel.Event{Type: kernel.EventDone})
	})
	rt := (&session.Plugin{Store: store}).Wrap(inner)
	if err := rt.Run(ctx, &kernel.Request{SessionID: "s1", Messages: []*schema.AgenticMessage{schema.UserAgenticMessage("new question")}}, func(kernel.Event) error { return nil }); err != nil {
		t.Fatalf("Run: %v", err)
	}
	history, err := session.LoadMessages(ctx, store, "s1")
	if err != nil {
		t.Fatal(err)
	}
	if got := texts(history); len(got) != 2 || got[0] != "compacted history" || got[1] != "post-compaction" {
		t.Fatalf("history = %q", got)
	}
	res, err := store.LoadEvents(ctx, "s1", nil)
	if err != nil {
		t.Fatal(err)
	}
	if len(res.Events) != 2 || res.Events[0].Kind != kernel.SessionEventMessagesReplaced || res.Events[1].Kind != kernel.SessionEventMessage {
		t.Fatalf("events = %+v", res.Events)
	}
}
