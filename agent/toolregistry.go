package agent

import (
	"context"
	"errors"
	"fmt"
	"sort"
	"strings"
	"sync"

	"github.com/cloudwego/eino/components/tool"
)

// ToolRegistry resolves tool names from a Definition to concrete Eino tools.
// It is the per-agent tool allow-list boundary: a Factory gives each runtime
// only the tools named by its Definition instead of every globally registered
// tool.
type ToolRegistry struct {
	mu    sync.RWMutex
	tools map[string]tool.BaseTool
}

// NewToolRegistry builds a registry and registers tools by their Info().Name.
func NewToolRegistry(tools ...tool.BaseTool) (*ToolRegistry, error) {
	r := &ToolRegistry{}
	for _, t := range tools {
		if err := r.Register(t); err != nil {
			return nil, err
		}
	}
	return r, nil
}

// Register adds one tool by its Info().Name. Duplicate names are rejected.
func (r *ToolRegistry) Register(t tool.BaseTool) error {
	if r == nil {
		return errors.New("agent: nil tool registry")
	}
	if t == nil {
		return errors.New("agent: nil tool")
	}
	info, err := t.Info(context.Background())
	if err != nil {
		return fmt.Errorf("agent: inspect tool: %w", err)
	}
	if info == nil || strings.TrimSpace(info.Name) == "" {
		return errors.New("agent: tool has an empty Info().Name")
	}
	name := strings.TrimSpace(info.Name)
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.tools == nil {
		r.tools = make(map[string]tool.BaseTool)
	}
	if _, exists := r.tools[name]; exists {
		return fmt.Errorf("agent: duplicate tool name %q", name)
	}
	r.tools[name] = t
	return nil
}

// Resolve returns tools in the requested order. An unknown name is an error.
func (r *ToolRegistry) Resolve(ctx context.Context, names []string) ([]tool.BaseTool, error) {
	if len(names) == 0 {
		return nil, nil
	}
	if r == nil {
		return nil, errors.New("agent: tools requested but no ToolRegistry is configured")
	}
	r.mu.RLock()
	defer r.mu.RUnlock()
	out := make([]tool.BaseTool, 0, len(names))
	for _, raw := range names {
		name := strings.TrimSpace(raw)
		if name == "" {
			return nil, errors.New("agent: tool name must not be empty")
		}
		t, ok := r.tools[name]
		if !ok {
			return nil, fmt.Errorf("agent: unknown tool %q", name)
		}
		out = append(out, t)
	}
	return out, nil
}

// Names returns the registered tool names in sorted order.
func (r *ToolRegistry) Names() []string {
	if r == nil {
		return nil
	}
	r.mu.RLock()
	defer r.mu.RUnlock()
	names := make([]string, 0, len(r.tools))
	for name := range r.tools {
		names = append(names, name)
	}
	sort.Strings(names)
	return names
}

// Has reports whether a tool name is registered.
func (r *ToolRegistry) Has(name string) bool {
	if r == nil {
		return false
	}
	r.mu.RLock()
	defer r.mu.RUnlock()
	_, ok := r.tools[strings.TrimSpace(name)]
	return ok
}
