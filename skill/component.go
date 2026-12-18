package skill

import (
	"context"
	"errors"
	"fmt"

	"github.com/cloudwego/eino/adk"
	einoskill "github.com/cloudwego/eino/adk/middlewares/skill"
	"github.com/cloudwego/eino/schema"
)

// Config is the optional ioc config subtree for the skill middleware, bound from
// "eino.skill". Dirs is used only when no Backend component is injected.
type Config struct {
	Dirs          []string "yaml:\"dirs\" json:\"dirs\""
	SkillToolName string   "yaml:\"skill_tool_name\" json:\"skill_tool_name\""
}

// Component is an ioc component that builds Eino's official typed skill
// middleware. It embeds adk.TypedChatModelAgentMiddleware[*schema.AgenticMessage],
// so it can be injected into []adk.TypedChatModelAgentMiddleware or into
// adkchat.Loop.Handlers after initialization.
//
// Backend precedence: an injected skill.Backend component wins; otherwise
// Config.Dirs builds a DirBackend. AgentHub and ModelHub are optional Eino
// components used by fork / fork_with_context skills.
type Component struct {
	adk.TypedChatModelAgentMiddleware[*schema.AgenticMessage]
	Backend  Backend                                         `wire:",required=false"`
	AgentHub einoskill.TypedAgentHub[*schema.AgenticMessage] `wire:",required=false"`
	ModelHub einoskill.TypedModelHub[*schema.AgenticMessage] `wire:",required=false"`
	Config   *Config                                         `prefix:"eino.skill,required=false"`
}

// AfterPropertiesSet builds the Eino skill middleware from the injected backend
// (or eino.skill.dirs) and stores it in the embedded middleware field.
func (c *Component) AfterPropertiesSet(ctx context.Context) error {
	if c == nil {
		return errors.New("skill: nil component")
	}
	var cfg Config
	if c.Config != nil {
		cfg = *c.Config
	}
	backend := c.Backend
	if backend == nil {
		if len(cfg.Dirs) == 0 {
			return errors.New("skill: backend is required: inject a skill.Backend component or set eino.skill.dirs")
		}
		b, err := NewDirBackend(cfg.Dirs...)
		if err != nil {
			return err
		}
		backend = b
	}
	einoCfg := &einoskill.TypedConfig[*schema.AgenticMessage]{
		Backend:  backend,
		AgentHub: c.AgentHub,
		ModelHub: c.ModelHub,
	}
	if cfg.SkillToolName != "" {
		name := cfg.SkillToolName
		einoCfg.SkillToolName = &name
	}
	mw, err := einoskill.NewTyped(ctx, einoCfg)
	if err != nil {
		return fmt.Errorf("skill: build middleware: %w", err)
	}
	c.TypedChatModelAgentMiddleware = mw
	return nil
}

var _ adk.TypedChatModelAgentMiddleware[*schema.AgenticMessage] = (*Component)(nil)
