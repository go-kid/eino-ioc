// Package agentioc is the optional ioc adapter for the agent Factory.
//
// It only assembles parameters from ioc (e.g. YAML eino.agents.definitions) and
// shared dependencies, then calls agent.Factory/agent.Registry. It does not
// construct models, tools, middleware, loops or runtimes itself.
package agentioc

import (
	"context"
	"errors"
	"fmt"

	"github.com/cloudwego/eino/components/tool"

	"github.com/go-kid/eino-ioc/agent"
	"github.com/go-kid/eino-ioc/compact"
	"github.com/go-kid/eino-ioc/hitl"
	"github.com/go-kid/eino-ioc/kernel"
)

// Config is the optional ioc config subtree bound from "eino.agents".
type Config struct {
	Definitions []*agent.Definition `yaml:"definitions" json:"definitions"`
}

// RuntimeHost is an ioc component that loads Definitions from config, calls the
// agent Factory for each and exposes a Ready multi-agent Router as Runtime.
//
// Shared dependencies are ordinary ioc components: tools, session store,
// observers, HITL services and compact auditors. ModelBuilder is optional and
// normally left nil (definitions carry eino.chat-shaped model config).
type RuntimeHost struct {
	Config          *Config                  `prefix:"eino.agents,required=false"`
	Tools           []tool.BaseTool          `wire:",required=false"`
	SessionStore    kernel.SessionEventStore `wire:",required=false"`
	Observers       []kernel.Observer        `wire:",required=false"`
	Questions       *hitl.Questions          `wire:",required=false"`
	Approvals       *hitl.Approvals          `wire:",required=false"`
	CompactAuditors []compact.Auditor        `wire:",required=false"`
	ModelBuilder    agent.ModelBuilder       `yaml:"-" json:"-"`

	// Registry exposes version resolution/reload; Runtime is always a Router.
	Registry *agent.Registry
	Runtime  kernel.Runtime
}

// AfterPropertiesSet builds all configured agents through agent.Factory and
// exposes their Router. Configuration is required; DB-driven callers can use
// agent.Factory/Registry directly without this ioc adapter.
func (h *RuntimeHost) AfterPropertiesSet(ctx context.Context) error {
	if h == nil {
		return errors.New("agentioc: nil runtime host")
	}
	if h.Config == nil || len(h.Config.Definitions) == 0 {
		return errors.New("agentioc: eino.agents.definitions must contain at least one agent")
	}
	tools, err := agent.NewToolRegistry(h.Tools...)
	if err != nil {
		return fmt.Errorf("agentioc: tool registry: %w", err)
	}
	factory := &agent.Factory{
		Tools:           tools,
		SessionStore:    h.SessionStore,
		Observers:       h.Observers,
		Questions:       h.Questions,
		Approvals:       h.Approvals,
		CompactAuditors: h.CompactAuditors,
		ModelBuilder:    h.ModelBuilder,
	}
	registry := agent.NewRegistry(factory)
	if err := registry.Load(ctx, h.Config.Definitions); err != nil {
		return fmt.Errorf("agentioc: load agents: %w", err)
	}
	h.Registry = registry
	h.Runtime = registry.Router()
	return nil
}
