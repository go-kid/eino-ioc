// Package agent provides the runtime, data-driven agent assembly layer.
//
// Definition is pure, serializable configuration (JSON/YAML) that a Factory
// turns into a kernel.Runtime. The Factory uses only ordinary Go builders and
// shared platform dependencies; it does not import ioc or read configuration
// files. ioc can optionally load/produce a Definition and call the Factory.
package agent

import (
	"errors"
	"fmt"
	"strings"

	"github.com/go-kid/eino-ioc"
	"github.com/go-kid/eino-ioc/approval"
	"github.com/go-kid/eino-ioc/compact"
	"github.com/go-kid/eino-ioc/prompt"
	"github.com/go-kid/eino-ioc/skill"
)

// PromptSpec configures the optional stable and/or dynamic prompt middleware.
type PromptSpec struct {
	Static  *prompt.StaticConfig  `json:"static,omitempty" yaml:"static,omitempty"`
	Dynamic *prompt.DynamicConfig `json:"dynamic,omitempty" yaml:"dynamic,omitempty"`
}

// Definition is the data-only description of one agent. It is the contract
// shared by a Factory (which builds a Runtime from it) and by ioc/DB loaders
// (which produce it). It must not contain live objects or plaintext secrets.
//
// The Factory adds built-in middleware in a fixed order: static prompt, skill,
// dynamic prompt, compact, askuser, approval. Tools are resolved by name from a
// ToolRegistry; only the named subset is visible to this agent.
type Definition struct {
	// ID is the stable agent identity used by Registry/Router.
	ID string `json:"id" yaml:"id"`
	// Version is optional. Registry caches versions as ID@Version.
	Version string `json:"version,omitempty" yaml:"version,omitempty"`
	// Name is the Eino/ADK agent name; defaults to ID.
	Name        string `json:"name,omitempty" yaml:"name,omitempty"`
	Description string `json:"description,omitempty" yaml:"description,omitempty"`

	// Model is the OpenAI-compatible AgenticModel config (eino.chat shape).
	// It may be nil only when the Factory has a ModelBuilder override.
	Model *einoioc.ChatConfig `json:"model,omitempty" yaml:"model,omitempty"`

	Instruction     string   `json:"instruction,omitempty" yaml:"instruction,omitempty"`
	MaxIterations   int      `json:"max_iterations,omitempty" yaml:"max_iterations,omitempty"`
	EnableStreaming bool     `json:"enable_streaming,omitempty" yaml:"enable_streaming,omitempty"`
	InternalTools   []string `json:"internal_tools,omitempty" yaml:"internal_tools,omitempty"`

	// Tools is the ordered allow-list of ToolRegistry names for this agent.
	Tools []string `json:"tools,omitempty" yaml:"tools,omitempty"`

	// ContextWindow is used by dynamic prompt and compact. Zero uses the
	// contextmeter default (300000).
	ContextWindow int `json:"context_window,omitempty" yaml:"context_window,omitempty"`

	Prompt   *PromptSpec      `json:"prompt,omitempty" yaml:"prompt,omitempty"`
	Skills   *skill.Config    `json:"skills,omitempty" yaml:"skills,omitempty"`
	Compact  *compact.Config  `json:"compact,omitempty" yaml:"compact,omitempty"`
	AskUser  bool             `json:"ask_user,omitempty" yaml:"ask_user,omitempty"`
	Approval *approval.Config `json:"approval,omitempty" yaml:"approval,omitempty"`

	// Session wraps the runtime with session.Plugin (requires Factory.SessionStore).
	Session bool `json:"session,omitempty" yaml:"session,omitempty"`
}

// AgentName returns the ADK agent name, defaulting to the definition ID.
func (d *Definition) AgentName() string {
	if d == nil {
		return ""
	}
	if name := strings.TrimSpace(d.Name); name != "" {
		return name
	}
	return strings.TrimSpace(d.ID)
}

// Validate checks the agent identity and the shape of the tool allow-list.
// Model presence is checked by Factory.Build so a custom ModelBuilder can
// supply a model without a serialized ChatConfig.
func (d *Definition) Validate() error {
	if d == nil {
		return errors.New("agent: nil definition")
	}
	if strings.TrimSpace(d.ID) == "" {
		return errors.New("agent: definition id is required")
	}
	if d.MaxIterations < 0 {
		return errors.New("agent: max_iterations must be >= 0")
	}
	if d.ContextWindow < 0 {
		return errors.New("agent: context_window must be >= 0")
	}
	seen := make(map[string]struct{}, len(d.Tools))
	for i, raw := range d.Tools {
		name := strings.TrimSpace(raw)
		if name == "" {
			return fmt.Errorf("agent: tools[%d] is empty", i)
		}
		if _, dupe := seen[name]; dupe {
			return fmt.Errorf("agent: duplicate tool %q", name)
		}
		seen[name] = struct{}{}
	}
	return nil
}

func definitionKey(d *Definition) string {
	if d == nil {
		return ""
	}
	id := strings.TrimSpace(d.ID)
	if version := strings.TrimSpace(d.Version); version != "" {
		return id + "@" + version
	}
	return id
}
