// Package adkchat is the built-in Eino ADK loop plugin. It implements
// kernel.Loop by building an adk.TypedChatModelAgent over *schema.AgenticMessage:
// without tools it is a plain chat loop, with tools it runs the ADK ReAct loop.
// New loops (for example DeepAgent) are separate kernel.Loop implementations.
package adkchat

import (
	"context"
	"errors"

	"github.com/cloudwego/eino/adk"
	"github.com/cloudwego/eino/components/model"
	"github.com/cloudwego/eino/components/tool"
	"github.com/cloudwego/eino/compose"
	"github.com/cloudwego/eino/schema"

	"github.com/go-kid/eino-ioc/adkruntime"
	"github.com/go-kid/eino-ioc/kernel"
)

// PluginName is the stable name of this loop plugin.
const PluginName = "adk-chat"

// Config is the ioc config subtree for this loop, bound from "eino.loop".
type Config struct {
	AgentName       string "yaml:\"agent_name\" json:\"agent_name\""
	Description     string "yaml:\"description\" json:\"description\""
	Instruction     string "yaml:\"instruction\" json:\"instruction\""
	MaxIterations   int    "yaml:\"max_iterations\" json:\"max_iterations\""
	EnableStreaming bool   "yaml:\"enable_streaming\" json:\"enable_streaming\""
	// InternalTools lists tool names whose call/result events are marked Internal
	// by adkruntime (hidden from stream/callback, visible to observers). When
	// empty it defaults to ["compact_context"].
	InternalTools []string "yaml:\"internal_tools\" json:\"internal_tools\""
}

// Loop is an ioc component implementing kernel.Loop. Its dependencies are
// injected: the agentic model and all registered tools. Config comes from the
// "eino.loop" subtree when present.
type Loop struct {
	Model model.AgenticModel `wire:""`
	Tools []tool.BaseTool    `wire:",required=false"`
	// Handlers are optional typed ChatModelAgent middlewares, for example the
	// skill.Component or any other adk.TypedChatModelAgentMiddleware plugin.
	Handlers []adk.TypedChatModelAgentMiddleware[*schema.AgenticMessage] `wire:",required=false"`
	Config   *Config                                                     `prefix:"eino.loop,required=false"`
}

// Name implements kernel.Loop.
func (l *Loop) Name() string { return PluginName }

// Qualifier implements ioc's optional WireQualifier interface. It lets a
// consumer select this loop by name when more than one loop plugin is
// registered: `Loop kernel.Loop "wire:\",qualifier=adk-chat\""`.
func (l *Loop) Qualifier() string { return PluginName }

// Build implements kernel.Loop. It creates a typed ADK ChatModelAgent and
// wraps it in adkruntime, returning the executable kernel.Runtime.
func (l *Loop) Build(ctx context.Context) (kernel.Runtime, error) {
	if l == nil {
		return nil, errors.New("adkchat: nil loop")
	}
	if l.Model == nil {
		return nil, errors.New("adkchat: model is required; inject a model.AgenticModel")
	}
	cfg := Config{}
	if l.Config != nil {
		cfg = *l.Config
	}
	agentName := cfg.AgentName
	if agentName == "" {
		agentName = "eino-ioc-agent"
	}
	agentCfg := &adk.TypedChatModelAgentConfig[*schema.AgenticMessage]{
		Name:        agentName,
		Description: cfg.Description,
		Instruction: cfg.Instruction,
		Model:       l.Model,
	}
	if cfg.MaxIterations > 0 {
		agentCfg.MaxIterations = cfg.MaxIterations
	}
	if len(l.Tools) > 0 {
		agentCfg.ToolsConfig = adk.ToolsConfig{
			ToolsNodeConfig: compose.ToolsNodeConfig{Tools: l.Tools},
		}
	}
	if len(l.Handlers) > 0 {
		agentCfg.Handlers = l.Handlers
	}
	ag, err := adk.NewTypedChatModelAgent(ctx, agentCfg)
	if err != nil {
		return nil, err
	}
	internalTools := cfg.InternalTools
	if len(internalTools) == 0 {
		internalTools = []string{"compact_context"}
	}
	return adkruntime.New(ctx, &adkruntime.Config{
		Agent:           ag,
		EnableStreaming: cfg.EnableStreaming,
		InternalTools:   internalTools,
	})
}

var _ kernel.Loop = (*Loop)(nil)
