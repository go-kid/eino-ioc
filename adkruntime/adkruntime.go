// Package adkruntime adapts an Eino ADK Agent/Runner to eino-ioc's standard
// kernel.Runtime contract.
package adkruntime

import (
	"context"
	"errors"
	"fmt"
	"io"

	"github.com/cloudwego/eino/adk"
	"github.com/cloudwego/eino/schema"

	"github.com/go-kid/eino-ioc/kernel"
)

// Config is the ioc-friendly input to New.
type Config struct {
	Agent           adk.Agent
	EnableStreaming bool
	CheckPointStore adk.CheckPointStore
}

// Runtime implements kernel.Runtime over an Eino ADK Runner.
type Runtime struct {
	runner *adk.Runner
}

// New builds a kernel.Runtime backed by an Eino ADK agent.
func New(ctx context.Context, cfg *Config) (*Runtime, error) {
	if cfg == nil || cfg.Agent == nil {
		return nil, errors.New("adkruntime: nil agent")
	}
	return &Runtime{runner: adk.NewRunner(ctx, adk.RunnerConfig{
		Agent:           cfg.Agent,
		EnableStreaming: cfg.EnableStreaming,
		CheckPointStore: cfg.CheckPointStore,
	})}, nil
}

// FromRunner wraps an existing Runner.
func FromRunner(r *adk.Runner) *Runtime { return &Runtime{runner: r} }

// Run executes req through the ADK Runner and maps AgentEvents to standard
// kernel.Events. Every MessageOutput (complete messages and stream chunks) is
// emitted as EventMessage. A final EventDone carries the last reported usage.
func (r *Runtime) Run(ctx context.Context, req *kernel.Request, emit kernel.EmitFunc) error {
	if r == nil || r.runner == nil {
		return errors.New("adkruntime: nil runner")
	}
	if req == nil {
		return errors.New("adkruntime: nil request")
	}
	if len(req.Messages) == 0 {
		return errors.New("adkruntime: request has no messages")
	}
	if emit == nil {
		return errors.New("adkruntime: nil emit")
	}

	iter := r.runner.Run(ctx, req.Messages)
	var lastUsage *schema.TokenUsage
	for {
		ev, ok := iter.Next()
		if !ok {
			break
		}
		if ev == nil {
			continue
		}
		if ev.Err != nil {
			return ev.Err
		}
		if ev.Output == nil || ev.Output.MessageOutput == nil {
			continue
		}
		mo := ev.Output.MessageOutput
		if mo.IsStreaming {
			if mo.MessageStream == nil {
				continue
			}
			if err := consumeStream(ev.AgentName, mo, emit, &lastUsage); err != nil {
				return err
			}
			continue
		}
		if mo.Message == nil {
			continue
		}
		if mo.Message.ResponseMeta != nil && mo.Message.ResponseMeta.Usage != nil {
			lastUsage = mo.Message.ResponseMeta.Usage
		}
		if err := emit(kernel.Event{
			Type:      kernel.EventMessage,
			AgentName: ev.AgentName,
			Role:      mo.Role,
			ToolName:  mo.ToolName,
			Message:   mo.Message,
		}); err != nil {
			return err
		}
	}
	return emit(kernel.Event{Type: kernel.EventDone, Usage: lastUsage})
}

func consumeStream(agentName string, mo *adk.MessageVariant, emit kernel.EmitFunc, lastUsage **schema.TokenUsage) error {
	defer mo.MessageStream.Close()
	for {
		chunk, err := mo.MessageStream.Recv()
		if errors.Is(err, io.EOF) {
			return nil
		}
		if err != nil {
			return fmt.Errorf("adkruntime: recv: %w", err)
		}
		if chunk == nil {
			continue
		}
		if chunk.ResponseMeta != nil && chunk.ResponseMeta.Usage != nil {
			*lastUsage = chunk.ResponseMeta.Usage
		}
		if err := emit(kernel.Event{
			Type:      kernel.EventMessage,
			AgentName: agentName,
			Role:      mo.Role,
			ToolName:  mo.ToolName,
			Message:   chunk,
		}); err != nil {
			return err
		}
	}
}

var _ kernel.Runtime = (*Runtime)(nil)
