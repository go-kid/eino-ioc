package kernel

import (
	"context"
	"errors"

	"github.com/cloudwego/eino/schema"
)

// Request is the standard object a Channel hands to a Runtime.
// Messages use Eino's AgenticMessage representation; eino-ioc only supports
// the AgenticModel message path.
type Request struct {
	ID        string
	SessionID string
	Messages  []*schema.AgenticMessage
	Stream    bool
	Metadata  map[string]any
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
	Data      any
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

// SessionStore is the replaceable session plugin seam.
type SessionStore interface {
	Load(ctx context.Context, sessionID string) ([]*schema.AgenticMessage, error)
	Save(ctx context.Context, sessionID string, messages []*schema.AgenticMessage) error
}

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
