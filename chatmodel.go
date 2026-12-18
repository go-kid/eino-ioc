package einoioc

import (
	"context"
	"errors"
	"time"

	einoopenai "github.com/cloudwego/eino-ext/components/model/openai"
	"github.com/cloudwego/eino/components/model"
)

// ChatConfig is the ioc config subtree for an OpenAI-compatible Eino chat model.
// ChatModelComponent binds it from the config prefix "eino.chat".
type ChatConfig struct {
	BaseURL             string "yaml:\"base_url\" json:\"base_url\""
	APIKey              string "yaml:\"api_key\" json:\"api_key\""
	Model               string "yaml:\"model\" json:\"model\""
	MaxCompletionTokens int    "yaml:\"max_completion_tokens\" json:\"max_completion_tokens\""
	ReasoningEffort     string "yaml:\"reasoning_effort\" json:\"reasoning_effort\""
	TimeoutSeconds      int    "yaml:\"timeout_seconds\" json:\"timeout_seconds\""
}

// NewChatModel builds the Eino chat model described by the config. It calls
// eino-ext's OpenAI-compatible adapter, so BaseURL should include the /v1 suffix
// for MiniMax (https://api.minimaxi.com/v1).
func (c *ChatConfig) NewChatModel(ctx context.Context) (model.BaseChatModel, error) {
	if c == nil {
		return nil, errors.New("einoioc: nil ChatConfig")
	}
	if c.Model == "" {
		return nil, errors.New("einoioc: chat config: model is required")
	}
	cfg := &einoopenai.ChatModelConfig{
		BaseURL: c.BaseURL,
		APIKey:  c.APIKey,
		Model:   c.Model,
	}
	if c.MaxCompletionTokens > 0 {
		n := c.MaxCompletionTokens
		cfg.MaxCompletionTokens = &n
	}
	if c.ReasoningEffort != "" {
		cfg.ReasoningEffort = einoopenai.ReasoningEffortLevel(c.ReasoningEffort)
	}
	if c.TimeoutSeconds > 0 {
		cfg.Timeout = time.Duration(c.TimeoutSeconds) * time.Second
	}
	return einoopenai.NewChatModel(ctx, cfg)
}

// ChatModelComponent is an ioc component that builds an Eino chat model from
// the "eino.chat" config subtree. It embeds model.BaseChatModel, so after
// AfterPropertiesSet the component itself satisfies the Eino interface and can
// be injected as model.BaseChatModel with the ioc wire tag.
type ChatModelComponent struct {
	model.BaseChatModel
	Cfg *ChatConfig "prefix:\"eino.chat\""
}

// AfterPropertiesSet implements ioc's InitializingComponentWithContext.
func (c *ChatModelComponent) AfterPropertiesSet(ctx context.Context) error {
	if c.Cfg == nil {
		return errors.New("einoioc: missing config subtree eino.chat")
	}
	cm, err := c.Cfg.NewChatModel(ctx)
	if err != nil {
		return err
	}
	c.BaseChatModel = cm
	return nil
}

var _ model.BaseChatModel = (*ChatModelComponent)(nil)
