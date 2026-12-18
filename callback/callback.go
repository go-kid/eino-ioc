// Package callback is the thin callback-style facade over the typed stream
// layer. It is aimed at quick prototypes and simple transports: fill the
// handlers you care about (for example write text chunks to an HTTP response),
// and let Run handle normalization and result accumulation.
//
// It is not a replacement for the raw kernel event stream or stream.Run; both
// remain available when a consumer needs full control.
package callback

import (
	"context"

	"github.com/cloudwego/eino/schema"
	"github.com/go-kid/eino-ioc/kernel"
	"github.com/go-kid/eino-ioc/stream"
)

// Handlers contains optional callbacks. Nil fields are skipped. Returning an
// error from any callback stops the run and is returned by Run.
type Handlers struct {
	// OnStart runs once before the runtime is invoked. Returning an error stops before Run.
	OnStart func(ctx context.Context, req *kernel.Request) error
	// OnStreamingText receives assistant text fragments (deltas while streaming, or a full text block otherwise).
	OnStreamingText func(ctx context.Context, delta string) error
	// OnReasoning receives model reasoning fragments.
	OnReasoning func(ctx context.Context, delta string) error
	// OnToolCall receives a tool call requested by the model.
	OnToolCall func(ctx context.Context, call stream.ToolCall) error
	// OnToolResult receives a tool result produced by the runtime.
	OnToolResult func(ctx context.Context, result stream.ToolResult) error
	// OnDone runs when the runtime emits its final done event.
	OnDone func(ctx context.Context, usage *schema.TokenUsage) error
}

// Run executes req on rt and dispatches typed stream events to the matching
// handlers. The accumulated stream.Result is returned for convenience; a
// partial Result is returned together with any error.
//
// Typical quick prototype:
//
//	var buf bytes.Buffer
//	_, err := callback.Run(ctx, rt, req, callback.Handlers{
//		OnStreamingText: func(_ context.Context, delta string) error {
//			_, err := buf.WriteString(delta)
//			return err
//		},
//	})
func Run(ctx context.Context, rt kernel.Runtime, req *kernel.Request, handlers Handlers) (*stream.Result, error) {
	if handlers.OnStart != nil {
		if err := handlers.OnStart(ctx, req); err != nil {
			return nil, err
		}
	}
	return stream.Run(ctx, rt, req, func(ctx context.Context, ev stream.Event) error {
		switch ev.Kind {
		case stream.KindText:
			if handlers.OnStreamingText != nil {
				return handlers.OnStreamingText(ctx, ev.Text)
			}
		case stream.KindReasoning:
			if handlers.OnReasoning != nil {
				return handlers.OnReasoning(ctx, ev.Reasoning)
			}
		case stream.KindToolCall:
			if handlers.OnToolCall != nil && ev.ToolCall != nil {
				return handlers.OnToolCall(ctx, *ev.ToolCall)
			}
		case stream.KindToolResult:
			if handlers.OnToolResult != nil && ev.ToolResult != nil {
				return handlers.OnToolResult(ctx, *ev.ToolResult)
			}
		case stream.KindDone:
			if handlers.OnDone != nil {
				return handlers.OnDone(ctx, ev.Usage)
			}
		}
		return nil
	})
}
