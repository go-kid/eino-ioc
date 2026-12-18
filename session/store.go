// Package session implements session history loading and saving for eino-ioc.
//
// The contract mirrors the shape of Eino ADK's unreleased 0.10 session work:
// SessionEventStore is an append-only typed event log; SessionEventMessage
// appends a message and SessionEventMessagesReplaced replaces the visible
// history (for example after compaction). eino-ioc currently implements the
// subset needed for message history; when Eino 0.10 is released, the plugin can
// be replaced by the runner's native session support with a thin adapter.
package session

import (
	"errors"
	"fmt"

	"github.com/cloudwego/eino/schema"
	"github.com/go-kid/eino-ioc/kernel"
)

var (
	// ErrInvalidEventID is returned when a session event has an empty event_id.
	ErrInvalidEventID = errors.New("session: invalid event_id")
	// ErrDuplicateEventID is returned when an event_id already exists in the session.
	ErrDuplicateEventID = errors.New("session: duplicate event_id")
	// ErrEventIDOutOfRange is returned when the After cursor is not found.
	ErrEventIDOutOfRange = errors.New("session: event_id out of range")
)

// ReplayMessages reconstructs the visible conversation from session events in
// order. A message event appends Message; a messages_replaced event replaces
// the current visible messages. Events without either field are ignored, which
// keeps the replay forward-compatible with upstream event kinds.
func ReplayMessages(events []*kernel.SessionEvent) ([]*schema.AgenticMessage, error) {
	var out []*schema.AgenticMessage
	for _, ev := range events {
		if ev == nil {
			continue
		}
		if ev.MessagesReplaced != nil {
			out = append([]*schema.AgenticMessage(nil), (*ev.MessagesReplaced)...)
			continue
		}
		if ev.Message != nil {
			out = append(out, ev.Message)
		}
	}
	return out, nil
}

func validateNewEvents(existingIDs map[string]struct{}, events []*kernel.SessionEvent) error {
	for _, ev := range events {
		if ev == nil || ev.EventID == "" {
			return ErrInvalidEventID
		}
		if _, ok := existingIDs[ev.EventID]; ok {
			return fmt.Errorf("%w: %s", ErrDuplicateEventID, ev.EventID)
		}
		existingIDs[ev.EventID] = struct{}{}
	}
	return nil
}

// SelectEvents applies Kinds, After, Reverse and Limit to an ordered event
// slice. It is the shared pagination rule for the built-in stores; custom
// database/object-store adapters can call it to reuse the same cursor semantics.
func SelectEvents(events []*kernel.SessionEvent, req *kernel.LoadSessionEventsRequest) ([]*kernel.SessionEvent, error) {
	if req == nil {
		req = &kernel.LoadSessionEventsRequest{}
	}
	var kindSet map[kernel.SessionEventKind]struct{}
	if len(req.Kinds) > 0 {
		kindSet = make(map[kernel.SessionEventKind]struct{}, len(req.Kinds))
		for _, k := range req.Kinds {
			kindSet[k] = struct{}{}
		}
	}
	filtered := make([]*kernel.SessionEvent, 0, len(events))
	for _, ev := range events {
		if ev == nil {
			continue
		}
		if kindSet != nil {
			if _, ok := kindSet[ev.Kind]; !ok {
				continue
			}
		}
		filtered = append(filtered, ev)
	}
	if req.After != "" {
		idx := -1
		for i, ev := range filtered {
			if ev.EventID == req.After {
				idx = i
				break
			}
		}
		if idx < 0 {
			return nil, fmt.Errorf("%w: %s", ErrEventIDOutOfRange, req.After)
		}
		if req.Reverse {
			filtered = reverseEvents(filtered[:idx])
		} else {
			filtered = filtered[idx+1:]
		}
	} else if req.Reverse {
		filtered = reverseEvents(filtered)
	}
	if req.Limit > 0 && len(filtered) > req.Limit {
		filtered = filtered[:req.Limit]
	}
	return filtered, nil
}

func reverseEvents(in []*kernel.SessionEvent) []*kernel.SessionEvent {
	out := make([]*kernel.SessionEvent, len(in))
	for i := range in {
		out[len(in)-1-i] = in[i]
	}
	return out
}

func resultFor(events []*kernel.SessionEvent) *kernel.LoadSessionEventsResult {
	if len(events) == 0 {
		return &kernel.LoadSessionEventsResult{}
	}
	return &kernel.LoadSessionEventsResult{
		Events: events,
		Next:   events[len(events)-1].EventID,
	}
}
