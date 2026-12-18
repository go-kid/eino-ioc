package observer_test

import (
	"context"
	"errors"
	"reflect"
	"testing"

	"github.com/cloudwego/eino/schema"
	"github.com/go-kid/eino-ioc/kernel"
	"github.com/go-kid/eino-ioc/observer"
)

type funcRuntime func(context.Context, *kernel.Request, kernel.EmitFunc) error

func (f funcRuntime) Run(ctx context.Context, req *kernel.Request, emit kernel.EmitFunc) error {
	return f(ctx, req, emit)
}

type recordingObserver struct {
	log    *[]string
	endErr error
}

func (o *recordingObserver) OnRunStart(context.Context, *kernel.Request) {
	*o.log = append(*o.log, "start")
}

func (o *recordingObserver) OnEvent(_ context.Context, ev kernel.Event) {
	*o.log = append(*o.log, "event:"+string(ev.Type))
}

func (o *recordingObserver) OnRunEnd(_ context.Context, _ *kernel.Request, err error) {
	o.endErr = err
	if err != nil {
		*o.log = append(*o.log, "end:err")
		return
	}
	*o.log = append(*o.log, "end:nil")
}

func TestObserverPluginWrapsRunAtFixedPoints(t *testing.T) {
	var log []string
	obs := &recordingObserver{log: &log}
	base := funcRuntime(func(_ context.Context, _ *kernel.Request, emit kernel.EmitFunc) error {
		if err := emit(kernel.Event{Type: kernel.EventMessage, Message: &schema.AgenticMessage{Role: schema.AgenticRoleTypeAssistant}}); err != nil {
			return err
		}
		return emit(kernel.Event{Type: kernel.EventDone})
	})
	rt := kernel.Chain(base, &observer.Plugin{Observers: []kernel.Observer{obs}})
	var got []kernel.Event
	if err := rt.Run(context.Background(), &kernel.Request{}, func(ev kernel.Event) error {
		got = append(got, ev)
		return nil
	}); err != nil {
		t.Fatalf("Run: %v", err)
	}
	want := []string{"start", "event:message", "event:done", "end:nil"}
	if !reflect.DeepEqual(log, want) {
		t.Fatalf("log = %v, want %v", log, want)
	}
	if len(got) != 2 {
		t.Fatalf("events = %d, want 2", len(got))
	}
	if obs.endErr != nil {
		t.Fatalf("OnRunEnd err = %v", obs.endErr)
	}
}

func TestObserverPluginSeesRunError(t *testing.T) {
	var log []string
	obs := &recordingObserver{log: &log}
	sentinel := errors.New("run failed")
	base := funcRuntime(func(context.Context, *kernel.Request, kernel.EmitFunc) error {
		return sentinel
	})
	rt := (&observer.Plugin{Observers: []kernel.Observer{obs}}).Wrap(base)
	err := rt.Run(context.Background(), &kernel.Request{}, func(kernel.Event) error { return nil })
	if !errors.Is(err, sentinel) {
		t.Fatalf("err = %v", err)
	}
	if !errors.Is(obs.endErr, sentinel) {
		t.Fatalf("OnRunEnd err = %v", obs.endErr)
	}
	if !reflect.DeepEqual(log, []string{"start", "end:err"}) {
		t.Fatalf("log = %v", log)
	}
}

func TestObserverPluginWithoutObserversReturnsNext(t *testing.T) {
	base := funcRuntime(func(context.Context, *kernel.Request, kernel.EmitFunc) error { return nil })
	if rt := (&observer.Plugin{}).Wrap(base); rt == nil {
		t.Fatal("Wrap returned nil")
	}
}
