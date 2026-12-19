// Package adkruntime adapts a typed Eino ADK Agent/Runner (AgenticMessage path)
// to eino-ioc's standard kernel.Runtime contract.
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
// Agent must be a typed ADK agent using *schema.AgenticMessage
// (for example the result of adk.NewTypedChatModelAgent).
type Config struct {
	Agent           adk.TypedAgent[*schema.AgenticMessage]
	EnableStreaming bool
	CheckPointStore adk.CheckPointStore
	// InternalTools lists tool names whose call/result messages are marked
	// kernel.Event.Internal so user-facing renderers can hide them.
	InternalTools []string
}

// Runtime implements kernel.Runtime over an Eino ADK TypedRunner on the
// AgenticMessage path.
type Runtime struct {
	runner        *adk.TypedRunner[*schema.AgenticMessage]
	internalTools []string
}

// New builds a kernel.Runtime backed by an Eino ADK agentic agent.
func New(ctx context.Context, cfg *Config) (*Runtime, error) {
	if cfg == nil || cfg.Agent == nil {
		return nil, errors.New("adkruntime: nil agent")
	}
	return &Runtime{
		runner: adk.NewTypedRunner(adk.TypedRunnerConfig[*schema.AgenticMessage]{
			Agent:           cfg.Agent,
			EnableStreaming: cfg.EnableStreaming,
			CheckPointStore: cfg.CheckPointStore,
		}),
		internalTools: append([]string(nil), cfg.InternalTools...),
	}, nil
}

// FromRunner wraps an existing typed Runner.
func FromRunner(r *adk.TypedRunner[*schema.AgenticMessage]) *Runtime {
	return &Runtime{runner: r}
}

// Run executes req through the typed ADK Runner and maps AgentEvents to
// standard kernel.Events. Every MessageOutput (complete AgenticMessage or
// stream chunk) is emitted as EventMessage with its agentic role. Tool calls
// and tool results stay in the message's ContentBlocks. A final EventDone
// carries the last reported usage.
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

	ctx = kernel.WithRunInfo(ctx, kernel.RunInfo{RequestID: req.ID, SessionID: req.SessionID, AgentID: req.AgentID})
	iter := r.runner.Run(ctx, req.Messages)
	var lastUsage *schema.TokenUsage
	streamSeq := 0
	internal := make(map[string]struct{}, len(r.internalTools))
	for _, name := range r.internalTools {
		if name != "" {
			internal[name] = struct{}{}
		}
	}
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
			streamSeq++
			if err := consumeStream(ev.AgentName, fmt.Sprintf("stream-%d", streamSeq), mo, emit, &lastUsage, internal); err != nil {
				return err
			}
			continue
		}
		msg := mo.Message
		if msg == nil {
			continue
		}
		if msg.ResponseMeta != nil && msg.ResponseMeta.TokenUsage != nil {
			lastUsage = msg.ResponseMeta.TokenUsage
		}
		if err := emit(kernel.Event{
			Type:      kernel.EventMessage,
			AgentName: ev.AgentName,
			Role:      agenticRole(mo.AgenticRole, msg),
			Message:   msg,
			Internal:  messageIsInternal(msg, internal),
		}); err != nil {
			return err
		}
	}
	return emit(kernel.Event{Type: kernel.EventDone, Usage: lastUsage})
}

func agenticRole(moRole schema.AgenticRoleType, msg *schema.AgenticMessage) schema.AgenticRoleType {
	if moRole != "" {
		return moRole
	}
	if msg != nil {
		return msg.Role
	}
	return ""
}

func consumeStream(agentName, streamID string, mo *adk.TypedMessageVariant[*schema.AgenticMessage], emit kernel.EmitFunc, lastUsage **schema.TokenUsage, internal map[string]struct{}) error {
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
		if chunk.ResponseMeta != nil && chunk.ResponseMeta.TokenUsage != nil {
			*lastUsage = chunk.ResponseMeta.TokenUsage
		}
		if err := emit(kernel.Event{
			Type:      kernel.EventMessage,
			AgentName: agentName,
			Role:      agenticRole(mo.AgenticRole, chunk),
			Message:   chunk,
			StreamID:  streamID,
			Internal:  messageIsInternal(chunk, internal),
		}); err != nil {
			return err
		}
	}
}

func messageIsInternal(msg *schema.AgenticMessage, names map[string]struct{}) bool {
	if msg == nil || len(names) == 0 {
		return false
	}
	for _, block := range msg.ContentBlocks {
		if block == nil {
			continue
		}
		if block.FunctionToolCall != nil {
			if _, ok := names[block.FunctionToolCall.Name]; ok {
				return true
			}
		}
		if block.FunctionToolResult != nil {
			if _, ok := names[block.FunctionToolResult.Name]; ok {
				return true
			}
		}
	}
	return false
}

var _ kernel.Runtime = (*Runtime)(nil)
