package kernel_test

import (
	"context"
	"errors"
	"testing"

	"github.com/cloudwego/eino/schema"
	"github.com/go-kid/eino-ioc/kernel"
)

type funcRuntime func(context.Context, *kernel.Request, kernel.EmitFunc) error

func (f funcRuntime) Run(ctx context.Context, req *kernel.Request, emit kernel.EmitFunc) error {
	return f(ctx, req, emit)
}

type recordPlugin struct {
	name string
	log  *[]string
}

func (p *recordPlugin) Wrap(next kernel.Runtime) kernel.Runtime {
	return funcRuntime(func(ctx context.Context, req *kernel.Request, emit kernel.EmitFunc) error {
		*p.log = append(*p.log, p.name)
		return next.Run(ctx, req, emit)
	})
}

func TestChainOrdersPluginsOutermostFirst(t *testing.T) {
	base := funcRuntime(func(_ context.Context, _ *kernel.Request, emit kernel.EmitFunc) error {
		if err := emit(kernel.Event{Type: kernel.EventMessage, Message: &schema.AgenticMessage{Role: schema.AgenticRoleTypeAssistant, ContentBlocks: []*schema.ContentBlock{schema.NewContentBlock(&schema.AssistantGenText{Text: "ok"})}}}); err != nil {
			return err
		}
		return emit(kernel.Event{Type: kernel.EventDone})
	})
	var log []string
	rt := kernel.Chain(base, &recordPlugin{name: "outer", log: &log}, &recordPlugin{name: "inner", log: &log})
	var got []kernel.Event
	if err := rt.Run(context.Background(), &kernel.Request{}, func(ev kernel.Event) error {
		got = append(got, ev)
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	if len(log) != 2 || log[0] != "outer" || log[1] != "inner" {
		t.Fatalf("plugin order = %v", log)
	}
	if len(got) != 2 || got[0].Type != kernel.EventMessage || got[1].Type != kernel.EventDone {
		t.Fatalf("events = %+v", got)
	}
}

type failPlugin struct{}

func (failPlugin) Wrap(next kernel.Runtime) kernel.Runtime {
	return funcRuntime(func(context.Context, *kernel.Request, kernel.EmitFunc) error {
		return errors.New("plugin failed")
	})
}

func TestChainCanShortCircuit(t *testing.T) {
	rt := kernel.Chain(funcRuntime(func(context.Context, *kernel.Request, kernel.EmitFunc) error {
		t.Fatal("base should not be called")
		return nil
	}), failPlugin{})
	if err := rt.Run(context.Background(), &kernel.Request{}, nil); err == nil {
		t.Fatal("expected plugin error")
	}
}
