// Package prompt provides stable and dynamic prompt plugins for eino-ioc's
// ChatModelAgent loop.
//
// Static prompts are appended to the agent Instruction in BeforeAgent, so they
// live at the stable start of the prompt. Dynamic prompts are appended to the
// tail of each model input by wrapping the model (WrapModel), which keeps the
// stable system + history prefix cacheable and never persists the volatile
// block into the agent state or session history.
package prompt

import (
	"context"
	"errors"
	"os"
	"strings"

	"github.com/cloudwego/eino/adk"
	"github.com/cloudwego/eino/schema"
)

// StaticConfig configures Static. Text and File are both optional individually;
// when both are set, File content follows Text. At least one must be non-empty.
type StaticConfig struct {
	Text string `yaml:"text" json:"text"`
	File string `yaml:"file" json:"file"`
}

// Static is a stable prompt plugin. Embedding the Eino base middleware gives it
// default no-op hooks; BeforeAgent appends its text to the agent instruction.
type Static struct {
	adk.TypedBaseChatModelAgentMiddleware[*schema.AgenticMessage]
	Config *StaticConfig `prefix:"eino.prompt.static,required=false"`
	text   string
}

// AfterPropertiesSet loads the stable prompt text.
func (s *Static) AfterPropertiesSet() error {
	if s == nil {
		return errors.New("prompt: nil Static")
	}
	var cfg StaticConfig
	if s.Config != nil {
		cfg = *s.Config
	}
	parts := make([]string, 0, 2)
	if t := strings.TrimSpace(cfg.Text); t != "" {
		parts = append(parts, t)
	}
	if cfg.File != "" {
		data, err := os.ReadFile(cfg.File)
		if err != nil {
			return errors.New("prompt: read static prompt file: " + err.Error())
		}
		if t := strings.TrimSpace(string(data)); t != "" {
			parts = append(parts, t)
		}
	}
	if len(parts) == 0 {
		return errors.New("prompt: Static requires eino.prompt.static.text or .file")
	}
	s.text = strings.Join(parts, "\n\n")
	return nil
}

// BeforeAgent appends the stable prompt to the instruction.
func (s *Static) BeforeAgent(ctx context.Context, runCtx *adk.ChatModelAgentContext) (context.Context, *adk.ChatModelAgentContext, error) {
	if s == nil || s.text == "" {
		return ctx, runCtx, errors.New("prompt: Static is not initialized")
	}
	runCtx.Instruction = appendInstruction(runCtx.Instruction, s.text)
	return ctx, runCtx, nil
}

func appendInstruction(base, addition string) string {
	base = strings.TrimSpace(base)
	addition = strings.TrimSpace(addition)
	if addition == "" {
		return base
	}
	if base == "" {
		return addition
	}
	return base + "\n\n" + addition
}
