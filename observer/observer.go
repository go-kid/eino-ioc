// Package observer provides a kernel.RuntimePlugin that invokes kernel.Observer
// hooks at fixed points around every Run. Observers are read-only taps for
// logging, tracing and metrics; they cannot rewrite a request or write a
// transport response.
package observer

import (
	"context"

	"github.com/go-kid/eino-ioc/kernel"
)

// Plugin adapts kernel.Observer components to a kernel.RuntimePlugin. Register
// it as an ordinary ioc component and collect it in []kernel.RuntimePlugin;
// its Observers field is filled by ioc interface-slice injection.
type Plugin struct {
	Observers []kernel.Observer `wire:",required=false"`
}

// Wrap implements kernel.RuntimePlugin.
func (p *Plugin) Wrap(next kernel.Runtime) kernel.Runtime {
	if p == nil || len(p.Observers) == 0 {
		return next
	}
	observers := make([]kernel.Observer, 0, len(p.Observers))
	for _, o := range p.Observers {
		if o != nil {
			observers = append(observers, o)
		}
	}
	if len(observers) == 0 {
		return next
	}
	return &observedRuntime{next: next, observers: observers}
}

type observedRuntime struct {
	next      kernel.Runtime
	observers []kernel.Observer
}

func (r *observedRuntime) Run(ctx context.Context, req *kernel.Request, emit kernel.EmitFunc) error {
	for _, o := range r.observers {
		o.OnRunStart(ctx, req)
	}
	err := r.next.Run(ctx, req, func(ev kernel.Event) error {
		for _, o := range r.observers {
			o.OnEvent(ctx, ev)
		}
		return emit(ev)
	})
	for _, o := range r.observers {
		o.OnRunEnd(ctx, req, err)
	}
	return err
}

var _ kernel.RuntimePlugin = (*Plugin)(nil)
