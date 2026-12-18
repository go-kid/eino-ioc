package session_test

import (
	"context"
	"errors"
	"reflect"
	"testing"

	"github.com/cloudwego/eino/schema"
	"github.com/go-kid/eino-ioc/kernel"
	"github.com/go-kid/eino-ioc/session"
)

func msg(text string) *schema.AgenticMessage { return schema.UserAgenticMessage(text) }

func event(id, text string) *kernel.SessionEvent {
	return &kernel.SessionEvent{EventID: id, Kind: kernel.SessionEventMessage, Message: msg(text)}
}

func TestReplayMessagesAppendsAndReplaces(t *testing.T) {
	m1, m2, m3, m4 := msg("one"), msg("two"), msg("three"), msg("four")
	replacement := []*schema.AgenticMessage{m2, m3}
	events := []*kernel.SessionEvent{
		event("1", "ignored"), // replaced below
		{EventID: "2", Kind: kernel.SessionEventMessagesReplaced, Message: m1, MessagesReplaced: &replacement},
		{EventID: "4", Kind: kernel.SessionEventMessage, Message: m4},
		{EventID: "5"}, // ignored future kind
		nil,
	}
	events[0].Message = m1
	got, err := session.ReplayMessages(events)
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(got, []*schema.AgenticMessage{m2, m3, m4}) {
		t.Fatalf("replay = %v", got)
	}
}

func TestInMemoryStorePagingFilteringAndErrors(t *testing.T) {
	ctx := context.Background()
	store := &session.InMemoryStore{} // zero value must work
	replacement := []*schema.AgenticMessage{msg("replacement")}
	events := []*kernel.SessionEvent{
		event("e1", "a"),
		{EventID: "e2", Kind: kernel.SessionEventMessagesReplaced, MessagesReplaced: &replacement},
		event("e3", "b"),
	}
	if err := store.AppendEvents(ctx, "s1", events); err != nil {
		t.Fatal(err)
	}
	if err := store.AppendEvents(ctx, "s2", []*kernel.SessionEvent{event("x", "other")}); err != nil {
		t.Fatal(err)
	}
	res, err := store.LoadEvents(ctx, "s1", nil)
	if err != nil {
		t.Fatal(err)
	}
	if len(res.Events) != 3 || res.Next != "e3" {
		t.Fatalf("load = %+v", res)
	}
	page, err := store.LoadEvents(ctx, "s1", &kernel.LoadSessionEventsRequest{After: "e1", Limit: 1})
	if err != nil {
		t.Fatal(err)
	}
	if len(page.Events) != 1 || page.Events[0].EventID != "e2" || page.Next != "e2" {
		t.Fatalf("page = %+v", page)
	}
	msgOnly, err := store.LoadEvents(ctx, "s1", &kernel.LoadSessionEventsRequest{Kinds: []kernel.SessionEventKind{kernel.SessionEventMessage}})
	if err != nil {
		t.Fatal(err)
	}
	if len(msgOnly.Events) != 2 || msgOnly.Events[0].EventID != "e1" || msgOnly.Events[1].EventID != "e3" {
		t.Fatalf("message filter = %+v", msgOnly.Events)
	}
	rev, err := store.LoadEvents(ctx, "s1", &kernel.LoadSessionEventsRequest{Reverse: true, Limit: 2})
	if err != nil {
		t.Fatal(err)
	}
	if len(rev.Events) != 2 || rev.Events[0].EventID != "e3" || rev.Events[1].EventID != "e2" {
		t.Fatalf("reverse = %+v", rev.Events)
	}
	if _, err := store.LoadEvents(ctx, "s1", &kernel.LoadSessionEventsRequest{After: "missing"}); !errors.Is(err, session.ErrEventIDOutOfRange) {
		t.Fatalf("bad cursor err = %v", err)
	}
	if err := store.AppendEvents(ctx, "s1", []*kernel.SessionEvent{event("e1", "dup")}); !errors.Is(err, session.ErrDuplicateEventID) {
		t.Fatalf("duplicate err = %v", err)
	}
	if err := store.AppendEvents(ctx, "s1", []*kernel.SessionEvent{{EventID: ""}}); !errors.Is(err, session.ErrInvalidEventID) {
		t.Fatalf("empty id err = %v", err)
	}
}

func TestFileStorePersistsAcrossInstances(t *testing.T) {
	ctx := context.Background()
	dir := t.TempDir()
	store, err := session.NewFileStore(dir)
	if err != nil {
		t.Fatal(err)
	}
	if err := store.AppendEvents(ctx, "weird/session:id", []*kernel.SessionEvent{event("f1", "a"), event("f2", "b")}); err != nil {
		t.Fatal(err)
	}
	// A fresh store instance reads the persisted file.
	store2, err := session.NewFileStore(dir)
	if err != nil {
		t.Fatal(err)
	}
	res, err := store2.LoadEvents(ctx, "weird/session:id", nil)
	if err != nil {
		t.Fatal(err)
	}
	if len(res.Events) != 2 || res.Events[0].EventID != "f1" || res.Next != "f2" {
		t.Fatalf("load = %+v", res)
	}
	if err := store2.AppendEvents(ctx, "weird/session:id", []*kernel.SessionEvent{event("f3", "c")}); err != nil {
		t.Fatal(err)
	}
	res, err = store2.LoadEvents(ctx, "weird/session:id", &kernel.LoadSessionEventsRequest{After: "f2"})
	if err != nil {
		t.Fatal(err)
	}
	if len(res.Events) != 1 || res.Events[0].EventID != "f3" {
		t.Fatalf("append/load = %+v", res)
	}
	if err := store2.AppendEvents(ctx, "weird/session:id", []*kernel.SessionEvent{event("f1", "dup")}); !errors.Is(err, session.ErrDuplicateEventID) {
		t.Fatalf("duplicate err = %v", err)
	}
	empty, err := store2.LoadEvents(ctx, "unknown", nil)
	if err != nil || len(empty.Events) != 0 {
		t.Fatalf("unknown session = %+v, %v", empty, err)
	}
}
