package prompt_test

import (
	"context"
	"strings"
	"testing"

	"github.com/cloudwego/eino/schema"
	"github.com/go-kid/ioc"
	"github.com/go-kid/ioc/app"
	"github.com/go-kid/ioc/configure/loader"

	"github.com/go-kid/eino-ioc/contextmeter"
	"github.com/go-kid/eino-ioc/kernel"
	"github.com/go-kid/eino-ioc/loop/adkchat"
	"github.com/go-kid/eino-ioc/prompt"
)

type promptHost struct {
	Loop    kernel.Loop            `wire:""`
	Plugins []kernel.RuntimePlugin `wire:",required=false"`
	Runtime kernel.Runtime
}

func (h *promptHost) AfterPropertiesSet(ctx context.Context) error {
	rt, err := h.Loop.Build(ctx)
	if err != nil {
		return err
	}
	h.Runtime = kernel.Chain(rt, h.Plugins...)
	return nil
}

func TestStaticAndDynamicPromptsWireIntoADKChatLoop(t *testing.T) {
	model := &captureModel{}
	meter := &contextmeter.Meter{Estimate: func([]*schema.AgenticMessage, []*schema.ToolInfo) int { return 500 }}
	host := &promptHost{}
	cfg := "eino:\n" +
		"  context:\n" +
		"    window: 1000\n" +
		"  loop:\n" +
		"    agent_name: prompt-test\n" +
		"    instruction: Base instruction.\n" +
		"  prompt:\n" +
		"    static:\n" +
		"      text: |\n" +
		"        Stable rule one.\n" +
		"    dynamic:\n" +
		"      role: user\n" +
		"      text: |\n" +
		"        used={{ .Used }} window={{ .Window }} pct={{ printf \"%.1f\" .UsedPercent }}\n"
	a, err := ioc.Run(
		app.SetComponents(host, model, meter, &prompt.Static{}, &prompt.Dynamic{}, &adkchat.Loop{}),
		app.SetConfigLoader(loader.NewRawLoader([]byte(cfg))),
	)
	if err != nil {
		t.Fatalf("ioc.Run: %v", err)
	}
	defer a.Close()
	if err := host.Runtime.Run(context.Background(), &kernel.Request{Messages: []*schema.AgenticMessage{schema.UserAgenticMessage("hello")}}, func(kernel.Event) error { return nil }); err != nil {
		t.Fatalf("Run: %v", err)
	}
	if len(model.in) == 0 {
		t.Fatal("model was not called")
	}
	if model.in[0].Role != schema.AgenticRoleTypeSystem || !strings.Contains(messageText(model.in[0]), "Base instruction.") || !strings.Contains(messageText(model.in[0]), "Stable rule one.") {
		t.Fatalf("system prompt = %+v text=%q", model.in[0], messageText(model.in[0]))
	}
	last := model.in[len(model.in)-1]
	text := messageText(last)
	if last.Role != schema.AgenticRoleTypeUser || !strings.Contains(text, "<dynamic_context>") || !strings.Contains(text, "used=500 window=1000 pct=50.0") {
		t.Fatalf("dynamic tail = role %q text %q", last.Role, text)
	}
}
