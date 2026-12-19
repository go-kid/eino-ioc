package agent

import (
	"context"
	"errors"
	"fmt"
	"sort"
	"strings"
	"sync"

	"github.com/go-kid/eino-ioc/kernel"
)

// Registry owns a set of already-built agent runtimes keyed by agent ID (and
// optional version). Load builds a complete new snapshot before swapping, so a
// DB refresh either succeeds atomically or leaves the previous runtimes active;
// in-flight runs keep their old runtime.
type Registry struct {
	factory *Factory

	mu       sync.RWMutex
	runtimes map[string]kernel.Runtime
	latest   map[string]string // agent ID -> key
}

// NewRegistry creates an empty registry backed by factory.
func NewRegistry(factory *Factory) *Registry {
	return &Registry{factory: factory}
}

// Load builds every Definition with the Factory and atomically replaces the
// registry contents. Definitions with the same ID may carry distinct versions;
// the last one in the slice becomes the latest for that ID.
func (r *Registry) Load(ctx context.Context, defs []*Definition) error {
	if r == nil {
		return errors.New("agent: nil registry")
	}
	if r.factory == nil {
		return errors.New("agent: registry has a nil factory")
	}
	runtimes := make(map[string]kernel.Runtime, len(defs))
	latest := make(map[string]string, len(defs))
	for _, def := range defs {
		if err := def.Validate(); err != nil {
			return err
		}
		id := strings.TrimSpace(def.ID)
		key := definitionKey(def)
		if _, exists := runtimes[key]; exists {
			return fmt.Errorf("agent: duplicate definition %q", key)
		}
		rt, err := r.factory.Build(ctx, def)
		if err != nil {
			return err
		}
		runtimes[key] = rt
		latest[id] = key
	}
	r.mu.Lock()
	r.runtimes = runtimes
	r.latest = latest
	r.mu.Unlock()
	return nil
}

// Resolve returns the latest runtime for agentID.
func (r *Registry) Resolve(ctx context.Context, agentID string) (kernel.Runtime, error) {
	if r == nil {
		return nil, errors.New("agent: nil registry")
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	id := strings.TrimSpace(agentID)
	if id == "" {
		return nil, errors.New("agent: agent id is required")
	}
	r.mu.RLock()
	key, ok := r.latest[id]
	rt := r.runtimes[key]
	r.mu.RUnlock()
	if !ok || rt == nil {
		return nil, fmt.Errorf("agent: unknown agent %q", id)
	}
	return rt, nil
}

// ResolveVersion returns the runtime for agentID@version. An empty version
// behaves like Resolve (latest).
func (r *Registry) ResolveVersion(ctx context.Context, agentID, version string) (kernel.Runtime, error) {
	if strings.TrimSpace(version) == "" {
		return r.Resolve(ctx, agentID)
	}
	if r == nil {
		return nil, errors.New("agent: nil registry")
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	key := strings.TrimSpace(agentID) + "@" + strings.TrimSpace(version)
	r.mu.RLock()
	rt := r.runtimes[key]
	r.mu.RUnlock()
	if rt == nil {
		return nil, fmt.Errorf("agent: unknown agent %q version %q", agentID, version)
	}
	return rt, nil
}

// IDs returns the currently registered agent IDs in sorted order.
func (r *Registry) IDs() []string {
	if r == nil {
		return nil
	}
	r.mu.RLock()
	defer r.mu.RUnlock()
	ids := make([]string, 0, len(r.latest))
	for id := range r.latest {
		ids = append(ids, id)
	}
	sort.Strings(ids)
	return ids
}

// Single returns the only registered runtime and its agent ID. It is used by
// Router as a convenient single-agent fallback when Request.AgentID is empty.
func (r *Registry) Single() (kernel.Runtime, string, bool) {
	if r == nil {
		return nil, "", false
	}
	r.mu.RLock()
	defer r.mu.RUnlock()
	if len(r.latest) != 1 {
		return nil, "", false
	}
	for id, key := range r.latest {
		rt := r.runtimes[key]
		if rt == nil {
			return nil, "", false
		}
		return rt, id, true
	}
	return nil, "", false
}

// Router returns a kernel.Runtime that dispatches to a registry entry.
func (r *Registry) Router() *Router {
	return &Router{Registry: r}
}

// ScopedSessionID namespaces a caller session ID by agent ID so two agents can
// safely share one SessionEventStore without colliding on "session-1".
func ScopedSessionID(agentID, sessionID string) string {
	agentID = strings.TrimSpace(agentID)
	sessionID = strings.TrimSpace(sessionID)
	if agentID == "" || sessionID == "" {
		return sessionID
	}
	return agentID + "/" + sessionID
}

// Router is a kernel.Runtime that resolves Request.AgentID to a registered
// runtime. Channels do not need to change: a multi-agent channel simply talks
// to Router instead of one agent Runtime. If Request.AgentID is empty and
// exactly one agent is registered, Router uses that single agent.
type Router struct {
	Registry *Registry
}

// Run implements kernel.Runtime.
func (r *Router) Run(ctx context.Context, req *kernel.Request, emit kernel.EmitFunc) error {
	if r == nil || r.Registry == nil {
		return errors.New("agent: nil router/registry")
	}
	if req == nil {
		return errors.New("agent: nil request")
	}
	if emit == nil {
		return errors.New("agent: nil emit")
	}
	agentID := strings.TrimSpace(req.AgentID)
	var rt kernel.Runtime
	var err error
	if agentID == "" {
		var id string
		var ok bool
		rt, id, ok = r.Registry.Single()
		if !ok {
			return errors.New("agent: request has no AgentID and the registry does not contain exactly one agent")
		}
		agentID = id
	} else {
		rt, err = r.Registry.Resolve(ctx, agentID)
		if err != nil {
			return err
		}
	}
	child := *req
	child.AgentID = agentID
	child.SessionID = ScopedSessionID(agentID, req.SessionID)
	return rt.Run(ctx, &child, emit)
}

var _ kernel.Runtime = (*Router)(nil)
