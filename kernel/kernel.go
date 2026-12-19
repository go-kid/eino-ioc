package kernel

import (
	"context"
	"errors"
	"time"

	"github.com/cloudwego/eino/schema"
)

// Request is the standard object a Channel hands to a Runtime.
// Messages use Eino's AgenticMessage representation; eino-ioc only supports
// the AgenticModel message path.
type Request struct {
	ID string
	// AgentID selects an agent when a Router/multi-agent runtime is used.
	// It is optional for single-agent runtimes.
	AgentID   string
	SessionID string
	Messages  []*schema.AgenticMessage
	Stream    bool
	Metadata  map[string]any
}

// RunInfo identifies the active Runtime.Run. It is carried in the context passed
// to a Runtime so plugins/tools (for example HITL question or approval tools)
// can route interactions and audit records without changing their signatures.
type RunInfo struct {
	RequestID string
	SessionID string
	AgentID   string
}

type runInfoKey struct{}

// WithRunInfo attaches the active run identity to ctx.
func WithRunInfo(ctx context.Context, info RunInfo) context.Context {
	return context.WithValue(ctx, runInfoKey{}, info)
}

// RunInfoFromContext returns the run identity attached by the runtime adapter,
// if any.
func RunInfoFromContext(ctx context.Context) (RunInfo, bool) {
	info, ok := ctx.Value(runInfoKey{}).(RunInfo)
	return info, ok
}

// EventType is the kind of a standard Runtime output event.
type EventType string

const (
	// EventMessage carries one *schema.AgenticMessage: a complete agentic message,
	// or (with ADK streaming enabled) one stream chunk. Tool calls and tool
	// results are represented by ContentBlocks inside the message.
	EventMessage EventType = "message"
	// EventDone marks the end of a successful Run. Usage, when known, is
	// the last usage reported by the runtime's AgenticResponseMeta.
	EventDone EventType = "done"
)

// Event is the standard response object a Runtime emits to a Channel.
type Event struct {
	Type      EventType
	AgentName string
	Role      schema.AgenticRoleType
	Message   *schema.AgenticMessage
	Usage     *schema.TokenUsage
	// StreamID groups EventMessage chunks produced from one streaming
	// MessageOutput. It is empty for complete messages. Consumers can aggregate
	// chunks sharing a StreamID with schema.ConcatAgenticMessages.
	StreamID string
	// Internal marks framework-internal traffic (for example compact_context
	// tool calls/results). The raw stream and observers still see it for audit,
	// but user-facing renderers (stream/callback) hide Internal events by default.
	Internal bool
	Data     any
}

// EmitFunc consumes one Event. Returning an error stops the Run.
type EmitFunc func(Event) error

// Runtime executes a Request and emits standard Events. An Eino ADK adapter
// lives in the adkruntime package.
type Runtime interface {
	Run(ctx context.Context, req *Request, emit EmitFunc) error
}

// Loop is the build-time plugin seam for an agent loop. A loop component owns
// its own injected dependencies (an AgenticModel, tools, loop config), builds
// the Eino ADK agent/runtime, and returns it as a Runtime. The built-in
// implementation is loop/adkchat (ChatModelAgent: plain chat without tools,
// ReAct when tools are present); new loops (for example DeepAgent) are added
// as additional implementations.
//
// RuntimePlugin, in contrast, decorates an already-built Runtime for each run.
type Loop interface {
	Name() string
	Build(ctx context.Context) (Runtime, error)
}

// Channel adapts one kind of ingress (HTTP APIs, WeChat, DingTalk, a packet
// protocol, ...) to the standard Request/Event objects and back. Serve blocks
// until the channel stops or ctx is done.
type Channel interface {
	Name() string
	Serve(ctx context.Context, rt Runtime) error
}

// RuntimePlugin decorates a Runtime. Plugins are plain ioc components; collect
// them with a []RuntimePlugin wire slice and apply them with Chain.
type RuntimePlugin interface {
	Wrap(next Runtime) Runtime
}

// Chain wraps base with plugins. The first plugin is the outermost layer.
func Chain(base Runtime, plugins ...RuntimePlugin) Runtime {
	for i := len(plugins) - 1; i >= 0; i-- {
		if plugins[i] != nil {
			base = plugins[i].Wrap(base)
		}
	}
	return base
}

// SessionEventKind classifies one entry in a session's append-only event log.
// The names mirror Eino ADK's unreleased 0.10 session contract so the store can
// be migrated to upstream session support when it is released.
type SessionEventKind string

const (
	// SessionEventMessage appends one message to the session history.
	SessionEventMessage SessionEventKind = "message"
	// SessionEventMessagesReplaced replaces the visible history (for example
	// after compaction).
	SessionEventMessagesReplaced SessionEventKind = "messages_replaced"
)

// SessionEvent is one persisted session event. eino-ioc currently persists the
// message and messages_replaced kinds; other event kinds can be ignored by
// replay. EventID is assigned by the writer and is unique within a session.
type SessionEvent struct {
	EventID          string                    `json:"event_id"`
	TurnID           string                    `json:"turn_id,omitempty"`
	Timestamp        time.Time                 `json:"timestamp,omitempty"`
	Kind             SessionEventKind          `json:"kind,omitempty"`
	Message          *schema.AgenticMessage    `json:"message,omitempty"`
	MessagesReplaced *[]*schema.AgenticMessage `json:"messages_replaced,omitempty"`
}

// LoadSessionEventsRequest configures session event loading. The field shape
// mirrors upstream Eino ADK 0.10: After is an exclusive event_id cursor, Limit
// is the page size (0 = no limit), Reverse asks for newest-first order, and
// Kinds filters by event kind.
type LoadSessionEventsRequest struct {
	After   string
	Limit   int
	Reverse bool
	Kinds   []SessionEventKind
}

// LoadSessionEventsResult is the response from SessionEventStore.LoadEvents.
// Next is the event_id of the last event in this page in the direction of travel.
type LoadSessionEventsResult struct {
	Events []*SessionEvent
	Next   string
}

// SessionEventStore is the provider-facing interface for a typed append-only
// session event log. It mirrors Eino ADK 0.10's SessionEventStore (without the
// generic parameter: eino-ioc only uses *schema.AgenticMessage).
type SessionEventStore interface {
	LoadEvents(ctx context.Context, sessionID string, req *LoadSessionEventsRequest) (*LoadSessionEventsResult, error)
	AppendEvents(ctx context.Context, sessionID string, events []*SessionEvent) error
}

// SessionStore is kept as an alias for the session event store seam.
type SessionStore = SessionEventStore

// Compactor is the replaceable context-compaction plugin seam. It returns the
// messages that should be sent to the runtime.
type Compactor interface {
	Compact(ctx context.Context, messages []*schema.AgenticMessage) ([]*schema.AgenticMessage, error)
}

// Observer is the replaceable logging/tracing/metrics plugin seam. The observer
// package's Plugin invokes these hooks around each Runtime.Run.
type Observer interface {
	OnRunStart(ctx context.Context, req *Request)
	OnEvent(ctx context.Context, ev Event)
	OnRunEnd(ctx context.Context, req *Request, err error)
}

// ErrNotImplemented can be returned by skeleton plugins.
var ErrNotImplemented = errors.New("eino-ioc: not implemented")
