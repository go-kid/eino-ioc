package agent

import (
	"context"
	"errors"
	"fmt"

	"github.com/cloudwego/eino/adk"
	"github.com/cloudwego/eino/components/model"
	"github.com/cloudwego/eino/components/tool"
	"github.com/cloudwego/eino/schema"

	"github.com/go-kid/eino-ioc"
	"github.com/go-kid/eino-ioc/approval"
	"github.com/go-kid/eino-ioc/askuser"
	"github.com/go-kid/eino-ioc/compact"
	"github.com/go-kid/eino-ioc/contextmeter"
	"github.com/go-kid/eino-ioc/hitl"
	"github.com/go-kid/eino-ioc/kernel"
	"github.com/go-kid/eino-ioc/loop/adkchat"
	"github.com/go-kid/eino-ioc/observer"
	"github.com/go-kid/eino-ioc/prompt"
	"github.com/go-kid/eino-ioc/session"
	"github.com/go-kid/eino-ioc/skill"
)

// ModelBuilder constructs an AgenticModel from a Definition's model spec.
// The default uses einoioc.ChatConfig.NewChatModel. Tests or SaaS deployments
// can supply a custom builder (model cache, provider registry, etc.).
type ModelBuilder func(ctx context.Context, spec *einoioc.ChatConfig) (model.AgenticModel, error)

// Factory assembles a kernel.Runtime from an Agent Definition and shared
// platform dependencies. It never reads YAML, never uses ioc, and never mutates
// the Definition. Built-in middleware is constructed per Build call in this
// fixed order: static prompt -> skill -> dynamic prompt -> compact -> askuser
// -> approval.
type Factory struct {
	Tools           *ToolRegistry
	SessionStore    kernel.SessionEventStore
	Observers       []kernel.Observer
	Questions       *hitl.Questions
	Approvals       *hitl.Approvals
	CompactAuditors []compact.Auditor
	ModelBuilder    ModelBuilder
}

// Build creates one isolated runtime for def. Only the tools named in def.Tools
// are visible; middleware and context windows are per-runtime, never global.
func (f *Factory) Build(ctx context.Context, def *Definition) (kernel.Runtime, error) {
	if f == nil {
		return nil, errors.New("agent: nil factory")
	}
	if err := def.Validate(); err != nil {
		return nil, err
	}
	if ctx == nil {
		ctx = context.Background()
	}

	mdl, err := f.buildModel(ctx, def)
	if err != nil {
		return nil, err
	}
	tools, err := f.buildTools(ctx, def)
	if err != nil {
		return nil, err
	}
	handlers, err := f.buildHandlers(ctx, def)
	if err != nil {
		return nil, err
	}

	loop := &adkchat.Loop{
		Model:    mdl,
		Tools:    tools,
		Handlers: handlers,
		Config: &adkchat.Config{
			AgentName:       def.AgentName(),
			Description:     def.Description,
			Instruction:     def.Instruction,
			MaxIterations:   def.MaxIterations,
			EnableStreaming: def.EnableStreaming,
			InternalTools:   append([]string(nil), def.InternalTools...),
		},
	}
	rt, err := loop.Build(ctx)
	if err != nil {
		return nil, fmt.Errorf("agent %q: build loop: %w", def.ID, err)
	}

	var plugins []kernel.RuntimePlugin
	if def.Session {
		if f.SessionStore == nil {
			return nil, fmt.Errorf("agent %q: session is enabled but Factory.SessionStore is nil", def.ID)
		}
		plugins = append(plugins, &session.Plugin{Store: f.SessionStore})
	}
	if len(f.Observers) > 0 {
		plugins = append(plugins, &observer.Plugin{Observers: f.Observers})
	}
	return kernel.Chain(rt, plugins...), nil
}

func (f *Factory) buildModel(ctx context.Context, def *Definition) (model.AgenticModel, error) {
	var (
		mdl model.AgenticModel
		err error
	)
	if f.ModelBuilder != nil {
		mdl, err = f.ModelBuilder(ctx, def.Model)
	} else {
		if def.Model == nil {
			return nil, fmt.Errorf("agent %q: definition.model is required (or configure Factory.ModelBuilder)", def.ID)
		}
		mdl, err = def.Model.NewChatModel(ctx)
	}
	if err != nil {
		return nil, fmt.Errorf("agent %q: build model: %w", def.ID, err)
	}
	if mdl == nil {
		return nil, fmt.Errorf("agent %q: model builder returned nil", def.ID)
	}
	return mdl, nil
}

func (f *Factory) buildTools(ctx context.Context, def *Definition) ([]tool.BaseTool, error) {
	if len(def.Tools) == 0 {
		return nil, nil
	}
	tools, err := f.Tools.Resolve(ctx, def.Tools)
	if err != nil {
		return nil, fmt.Errorf("agent %q: resolve tools: %w", def.ID, err)
	}
	return tools, nil
}

func (f *Factory) buildHandlers(ctx context.Context, def *Definition) ([]adk.TypedChatModelAgentMiddleware[*schema.AgenticMessage], error) {
	handlers := make([]adk.TypedChatModelAgentMiddleware[*schema.AgenticMessage], 0, 6)
	needsMeter := def.Compact != nil || (def.Prompt != nil && def.Prompt.Dynamic != nil)
	var meter *contextmeter.Meter
	if needsMeter {
		window := def.ContextWindow
		if window <= 0 {
			window = contextmeter.DefaultWindow
		}
		meter = &contextmeter.Meter{Window: window}
		if err := meter.AfterPropertiesSet(); err != nil {
			return nil, fmt.Errorf("agent %q: context meter: %w", def.ID, err)
		}
	}

	if def.Prompt != nil && def.Prompt.Static != nil {
		static := &prompt.Static{Config: def.Prompt.Static}
		if err := static.AfterPropertiesSet(); err != nil {
			return nil, fmt.Errorf("agent %q: static prompt: %w", def.ID, err)
		}
		handlers = append(handlers, static)
	}
	if def.Skills != nil {
		skillComponent := &skill.Component{Config: def.Skills}
		if err := skillComponent.AfterPropertiesSet(ctx); err != nil {
			return nil, fmt.Errorf("agent %q: skill middleware: %w", def.ID, err)
		}
		handlers = append(handlers, skillComponent)
	}
	if def.Prompt != nil && def.Prompt.Dynamic != nil {
		dynamic := &prompt.Dynamic{Meter: meter, Config: def.Prompt.Dynamic}
		if err := dynamic.AfterPropertiesSet(); err != nil {
			return nil, fmt.Errorf("agent %q: dynamic prompt: %w", def.ID, err)
		}
		handlers = append(handlers, dynamic)
	}
	if def.Compact != nil {
		compactor := &compact.Component{Meter: meter, Config: def.Compact, Auditors: f.CompactAuditors}
		if err := compactor.AfterPropertiesSet(); err != nil {
			return nil, fmt.Errorf("agent %q: compact middleware: %w", def.ID, err)
		}
		handlers = append(handlers, compactor)
	}
	if def.AskUser {
		if f.Questions == nil {
			return nil, fmt.Errorf("agent %q: ask_user is enabled but Factory.Questions is nil", def.ID)
		}
		asker := &askuser.Component{Questions: f.Questions}
		if err := asker.AfterPropertiesSet(); err != nil {
			return nil, fmt.Errorf("agent %q: askuser middleware: %w", def.ID, err)
		}
		handlers = append(handlers, asker)
	}
	if def.Approval != nil {
		if f.Approvals == nil {
			return nil, fmt.Errorf("agent %q: approval is configured but Factory.Approvals is nil", def.ID)
		}
		gate := &approval.Component{Approvals: f.Approvals, Config: def.Approval}
		if err := gate.AfterPropertiesSet(); err != nil {
			return nil, fmt.Errorf("agent %q: approval middleware: %w", def.ID, err)
		}
		handlers = append(handlers, gate)
	}
	return handlers, nil
}
