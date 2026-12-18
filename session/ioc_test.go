package session_test

import (
	"testing"

	"github.com/go-kid/eino-ioc/kernel"
	"github.com/go-kid/eino-ioc/session"
	"github.com/go-kid/ioc"
	"github.com/go-kid/ioc/app"
)

type sessionHost struct {
	Store   *session.JSONLStore    `wire:""`
	Plugins []kernel.RuntimePlugin `wire:""`
}

func TestSessionPluginWiresWithIOC(t *testing.T) {
	store, err := session.NewJSONLStore(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	host := &sessionHost{}
	a, err := ioc.Run(app.SetComponents(host, store, &session.Plugin{}))
	if err != nil {
		t.Fatalf("ioc.Run: %v", err)
	}
	defer a.Close()
	if host.Store != store {
		t.Fatal("store component was not injected")
	}
	if len(host.Plugins) != 1 {
		t.Fatalf("runtime plugins = %d, want 1", len(host.Plugins))
	}
	p, ok := host.Plugins[0].(*session.Plugin)
	if !ok {
		t.Fatalf("plugin type = %T", host.Plugins[0])
	}
	if p.Store != store {
		t.Fatalf("plugin Store = %p, want %p", p.Store, store)
	}
	if p.Compactor != nil {
		t.Fatalf("optional Compactor = %T, want nil", p.Compactor)
	}
}
