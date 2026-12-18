package session

import (
	"context"
	"sync"

	"github.com/go-kid/eino-ioc/kernel"
)

// InMemoryStore is a thread-safe, in-memory kernel.SessionEventStore.
// Its zero value is ready to use; NewInMemoryStore is a convenience.
type InMemoryStore struct {
	mu     sync.RWMutex
	events map[string][]*kernel.SessionEvent
}

// NewInMemoryStore creates an empty in-memory session event store.
func NewInMemoryStore() *InMemoryStore {
	return &InMemoryStore{events: make(map[string][]*kernel.SessionEvent)}
}

// LoadEvents implements kernel.SessionEventStore.
func (s *InMemoryStore) LoadEvents(ctx context.Context, sessionID string, req *kernel.LoadSessionEventsRequest) (*kernel.LoadSessionEventsResult, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	s.mu.RLock()
	defer s.mu.RUnlock()
	filtered, err := selectEvents(s.events[sessionID], req)
	if err != nil {
		return nil, err
	}
	out := append([]*kernel.SessionEvent(nil), filtered...)
	return resultFor(out), nil
}

// AppendEvents implements kernel.SessionEventStore. Event IDs must be non-empty
// and unique within the session.
func (s *InMemoryStore) AppendEvents(ctx context.Context, sessionID string, events []*kernel.SessionEvent) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.events == nil {
		s.events = make(map[string][]*kernel.SessionEvent)
	}
	existing := s.events[sessionID]
	ids := make(map[string]struct{}, len(existing)+len(events))
	for _, ev := range existing {
		if ev != nil {
			ids[ev.EventID] = struct{}{}
		}
	}
	if err := validateNewEvents(ids, events); err != nil {
		return err
	}
	next := make([]*kernel.SessionEvent, 0, len(existing)+len(events))
	next = append(next, existing...)
	next = append(next, events...)
	s.events[sessionID] = next
	return nil
}

var _ kernel.SessionEventStore = (*InMemoryStore)(nil)
