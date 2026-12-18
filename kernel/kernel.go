package kernel

import (
	"context"
	"errors"

	"github.com/cloudwego/eino/schema"
)

// Request is the standard object a Channel hands to a Runtime.
// Messages carry the full input (history included) in Eino's schema form.
type Request struct {
	ID        string
	SessionID string
	Messages  []*schema.Message
	Stream    bool
	Metadata  map[string]any
}

// EventType is the kind of a standard Runtime output event.
type EventType string

const (
	// EventMessage carries one schema.Message: a complete message, or (with
	// ADK streaming enabled) one stream chunk.
	EventMessage EventType = "message"
	// EventDone marks the end of a successful Run. Usage, when known, is
	// the last usage reported by the runtime.
	EventDone EventType = "done"
)

// Event is the standard response object a Runtime emits to a Channel.
type Event struct {
	Type      EventType
	AgentName string
	Role      schema.RoleType
	ToolName  string
	Message   *schema.Message
	Usage     *schema.TokenUsage
	Data      any
}

// EmitFunc consumes one Event. Returning an error stops the Run.
type EmitFunc func(Event) error

// Runtime executes a Request and emits standard Events. An Eino ADK adapter
// lives in the adkruntime package.
type Runtime interface {
	Run(ctx context.Context, req *Request, emit EmitFunc) error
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

// SessionStore is the replaceable session plugin seam.
type SessionStore interface {
	Load(ctx context.Context, sessionID string) ([]*schema.Message, error)
	Save(ctx context.Context, sessionID string, messages []*schema.Message) error
}

// Compactor is the replaceable context-compaction plugin seam. It returns the
// messages that should be sent to the runtime.
type Compactor interface {
	Compact(ctx context.Context, messages []*schema.Message) ([]*schema.Message, error)
}

// Observer is the replaceable logging/tracing/metrics plugin seam.
type Observer interface {
	OnRunStart(ctx context.Context, req *Request)
	OnEvent(ctx context.Context, ev Event)
	OnRunEnd(ctx context.Context, req *Request, err error)
}

// ErrNotImplemented can be returned by skeleton plugins.
var ErrNotImplemented = errors.New("eino-ioc: not implemented")
