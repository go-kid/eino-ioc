package session

import (
	"context"
	"errors"
	"fmt"
	"sync"
	"time"

	"github.com/cloudwego/eino/schema"
	"github.com/go-kid/eino-ioc/kernel"
	"github.com/google/uuid"
)

// ErrNoSessionRun is returned by ReplaceHistory when called outside a run that
// is being managed by session.Plugin.
var ErrNoSessionRun = errors.New("session: no active session run")

type runStateKey struct{}
type sessionIDKey struct{}

type runState struct {
	mu           sync.Mutex
	replacements [][]*schema.AgenticMessage
}

func (s *runState) addReplacement(messages []*schema.AgenticMessage) {
	cp := append([]*schema.AgenticMessage(nil), messages...)
	s.mu.Lock()
	s.replacements = append(s.replacements, cp)
	s.mu.Unlock()
}

func (s *runState) drainReplacements() [][]*schema.AgenticMessage {
	s.mu.Lock()
	defer s.mu.Unlock()
	if len(s.replacements) == 0 {
		return nil
	}
	out := s.replacements
	s.replacements = nil
	return out
}

// ReplaceHistory records a full replacement for the visible history of the
// active session turn. It is intended for plugins (such as compact) that run
// inside the agent loop: the next call to session.Plugin.Run persists one
// messages_replaced event and ignores outputs produced before the replacement.
func ReplaceHistory(ctx context.Context, messages []*schema.AgenticMessage) error {
	st, _ := ctx.Value(runStateKey{}).(*runState)
	if st == nil {
		return ErrNoSessionRun
	}
	st.addReplacement(messages)
	return nil
}

// SessionIDFromContext returns the session id of the active session.Plugin run,
// or an empty string when the context is not inside such a run.
func SessionIDFromContext(ctx context.Context) string {
	id, _ := ctx.Value(sessionIDKey{}).(string)
	return id
}

// Plugin is a kernel.RuntimePlugin that loads history from a SessionEventStore
// before each Run and appends the new turn's messages afterwards.
//
// It is opt-in: when Store is nil, or kernel.Request.SessionID is empty, the
// wrapped runtime runs unchanged. Register it as an ioc component and collect
// it in []kernel.RuntimePlugin. Store and Compactor are optional ioc fields;
// they are filled from the container when implementations exist.
//
// Runs for the same session are serialized inside the process so history does
// not fork. Cross-process single-writer guarantees are the Store's job.
type Plugin struct {
	Store     kernel.SessionEventStore `wire:",required=false"`
	Compactor kernel.Compactor         `wire:",required=false"`
	locks     sync.Map
}

// Wrap implements kernel.RuntimePlugin.
func (p *Plugin) Wrap(next kernel.Runtime) kernel.Runtime {
	if p == nil || next == nil || p.Store == nil {
		return next
	}
	return &sessionRuntime{next: next, plugin: p}
}

func (p *Plugin) lockFor(sessionID string) *sync.Mutex {
	v, _ := p.locks.LoadOrStore(sessionID, &sync.Mutex{})
	return v.(*sync.Mutex)
}

type sessionRuntime struct {
	next   kernel.Runtime
	plugin *Plugin
}

func (r *sessionRuntime) Run(ctx context.Context, req *kernel.Request, emit kernel.EmitFunc) error {
	if req == nil || req.SessionID == "" {
		return r.next.Run(ctx, req, emit)
	}
	mu := r.plugin.lockFor(req.SessionID)
	mu.Lock()
	defer mu.Unlock()

	history, err := LoadMessages(ctx, r.plugin.Store, req.SessionID)
	if err != nil {
		return fmt.Errorf("session: load %q: %w", req.SessionID, err)
	}
	working := make([]*schema.AgenticMessage, 0, len(history)+len(req.Messages))
	working = append(working, history...)
	working = append(working, req.Messages...)

	var replaced *[]*schema.AgenticMessage
	if r.plugin.Compactor != nil {
		compacted, err := r.plugin.Compactor.Compact(ctx, working)
		if err != nil {
			return fmt.Errorf("session: compact %q: %w", req.SessionID, err)
		}
		if compacted == nil {
			compacted = []*schema.AgenticMessage{}
		}
		if !sameMessages(working, compacted) {
			cp := append([]*schema.AgenticMessage(nil), compacted...)
			replaced = &cp
			working = compacted
		}
	}

	runReq := *req
	runReq.Messages = working
	st := &runState{}
	runCtx := context.WithValue(ctx, runStateKey{}, st)
	runCtx = context.WithValue(runCtx, sessionIDKey{}, req.SessionID)

	collector := &outputCollector{}
	turnID := uuid.NewString()
	now := time.Now().UTC()
	newMessageEvent := func(msg *schema.AgenticMessage) *kernel.SessionEvent {
		return &kernel.SessionEvent{
			EventID:   uuid.NewString(),
			TurnID:    turnID,
			Timestamp: now,
			Kind:      kernel.SessionEventMessage,
			Message:   msg,
		}
	}
	newReplacementEvent := func(messages []*schema.AgenticMessage) *kernel.SessionEvent {
		cp := append([]*schema.AgenticMessage(nil), messages...)
		return &kernel.SessionEvent{
			EventID:          uuid.NewString(),
			TurnID:           turnID,
			Timestamp:        now,
			Kind:             kernel.SessionEventMessagesReplaced,
			MessagesReplaced: &cp,
		}
	}

	var newEvents []*kernel.SessionEvent
	replacementSeen := false
	if replaced != nil {
		newEvents = append(newEvents, newReplacementEvent(*replaced))
		replacementSeen = true
	}
	applyReplacements := func() {
		for _, msgs := range st.drainReplacements() {
			newEvents = append(newEvents, newReplacementEvent(msgs))
			replacementSeen = true
			collector.reset()
		}
	}

	err = r.next.Run(runCtx, &runReq, func(ev kernel.Event) error {
		applyReplacements()
		switch ev.Type {
		case kernel.EventMessage:
			// Internal framework traffic (for example compact_context call/result
			// messages) must never be persisted as visible session history. The
			// event ordering relative to a mid-run replacement is not guaranteed
			// across platforms/runtimes, so filter by Event.Internal here rather
			// than relying only on collector.reset().
			if !ev.Internal {
				if err := collector.add(ev); err != nil {
					return err
				}
			}
		case kernel.EventDone:
			if err := collector.flush(); err != nil {
				return err
			}
		}
		if emit == nil {
			return nil
		}
		return emit(ev)
	})
	if err != nil {
		return err
	}
	applyReplacements()
	if err := collector.flush(); err != nil {
		return err
	}

	if !replacementSeen {
		inputEvents := make([]*kernel.SessionEvent, 0, len(req.Messages))
		for _, msg := range req.Messages {
			if msg != nil {
				inputEvents = append(inputEvents, newMessageEvent(msg))
			}
		}
		newEvents = append(inputEvents, newEvents...)
	}
	for _, msg := range collector.messages {
		if msg != nil {
			newEvents = append(newEvents, newMessageEvent(msg))
		}
	}
	if len(newEvents) == 0 {
		return nil
	}
	if err := r.plugin.Store.AppendEvents(ctx, req.SessionID, newEvents); err != nil {
		return fmt.Errorf("session: append %q: %w", req.SessionID, err)
	}
	return nil
}

// LoadMessages loads all replay-relevant events for a session (following the
// Next cursor) and reconstructs the visible message history.
func LoadMessages(ctx context.Context, store kernel.SessionEventStore, sessionID string) ([]*schema.AgenticMessage, error) {
	if store == nil {
		return nil, nil
	}
	kinds := []kernel.SessionEventKind{kernel.SessionEventMessage, kernel.SessionEventMessagesReplaced}
	var all []*kernel.SessionEvent
	after := ""
	for {
		res, err := store.LoadEvents(ctx, sessionID, &kernel.LoadSessionEventsRequest{After: after, Kinds: kinds})
		if err != nil {
			return nil, err
		}
		if res == nil || len(res.Events) == 0 {
			break
		}
		all = append(all, res.Events...)
		if res.Next == "" || res.Next == after {
			break
		}
		after = res.Next
	}
	return ReplayMessages(all)
}

type outputCollector struct {
	messages []*schema.AgenticMessage
	streamID string
	chunks   []*schema.AgenticMessage
}

func (c *outputCollector) add(ev kernel.Event) error {
	if ev.Message == nil {
		return nil
	}
	if ev.StreamID == "" {
		if err := c.flush(); err != nil {
			return err
		}
		c.messages = append(c.messages, ev.Message)
		return nil
	}
	if c.streamID != "" && c.streamID != ev.StreamID {
		if err := c.flush(); err != nil {
			return err
		}
	}
	c.streamID = ev.StreamID
	c.chunks = append(c.chunks, ev.Message)
	return nil
}

func (c *outputCollector) flush() error {
	if len(c.chunks) == 0 {
		c.streamID = ""
		return nil
	}
	msg := c.chunks[0]
	if len(c.chunks) > 1 {
		joined, err := schema.ConcatAgenticMessages(c.chunks)
		if err != nil {
			return fmt.Errorf("session: concat stream %q: %w", c.streamID, err)
		}
		msg = joined
	}
	if msg != nil {
		c.messages = append(c.messages, msg)
	}
	c.streamID = ""
	c.chunks = nil
	return nil
}

func (c *outputCollector) reset() {
	c.messages = nil
	c.streamID = ""
	c.chunks = nil
}

func sameMessages(a, b []*schema.AgenticMessage) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i] != b[i] {
			return false
		}
	}
	return true
}

var _ kernel.RuntimePlugin = (*Plugin)(nil)
