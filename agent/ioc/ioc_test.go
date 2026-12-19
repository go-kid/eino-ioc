package agentioc_test

import (
	"context"
	"fmt"
	"strings"
	"sync"
	"testing"

	"github.com/cloudwego/eino/components/model"
	"github.com/cloudwego/eino/components/tool"
	"github.com/cloudwego/eino/schema"
	"github.com/go-kid/ioc"
	"github.com/go-kid/ioc/app"
	"github.com/go-kid/ioc/configure/loader"

	"github.com/go-kid/eino-ioc"
	"github.com/go-kid/eino-ioc/agent/ioc"
	"github.com/go-kid/eino-ioc/kernel"
)

type fakeModel struct {
	mu        sync.Mutex
	name      string
	calls     [][]*schema.AgenticMessage
	toolNames [][]string
}

func (m *fakeModel) Generate(_ context.Context, in []*schema.AgenticMessage, opts ...model.Option) (*schema.AgenticMessage, error) {
	common := model.GetCommonOptions(&model.Options{}, opts...)
	var names []string
	for _, ti := range common.Tools {
		if ti != nil {
			names = append(names, ti.Name)
		}
	}
	m.mu.Lock()
	m.calls = append(m.calls, append([]*schema.AgenticMessage(nil), in...))
	m.toolNames = append(m.toolNames, names)
	m.mu.Unlock()
	return &schema.AgenticMessage{
		Role:          schema.AgenticRoleTypeAssistant,
		ContentBlocks: []*schema.ContentBlock{schema.NewContentBlock(&schema.AssistantGenText{Text: m.name + " ok"})},
	}, nil
}

func (m *fakeModel) Stream(ctx context.Context, in []*schema.AgenticMessage, opts ...model.Option) (*schema.StreamReader[*schema.AgenticMessage], error) {
	msg, err := m.Generate(ctx, in, opts...)
	if err != nil {
		return nil, err
	}
	return schema.StreamReaderFromArray([]*schema.AgenticMessage{msg}), nil
}

type fakeTool struct{ name string }

func (t *fakeTool) Info(context.Context) (*schema.ToolInfo, error) {
	return &schema.ToolInfo{Name: t.name, Desc: "fake " + t.name}, nil
}

func (t *fakeTool) InvokableRun(context.Context, string, ...tool.Option) (string, error) {
	return "ok", nil
}

type toolOne struct{ fakeTool }
type toolTwo struct{ fakeTool }

func systemText(msgs []*schema.AgenticMessage) string {
	for _, msg := range msgs {
		if msg != nil && msg.Role == schema.AgenticRoleTypeSystem {
			var b strings.Builder
			for _, block := range msg.ContentBlocks {
				if block != nil && block.UserInputText != nil {
					b.WriteString(block.UserInputText.Text)
				}
				if block != nil && block.AssistantGenText != nil {
					b.WriteString(block.AssistantGenText.Text)
				}
			}
			return b.String()
		}
	}
	return ""
}

func contains(values []string, want string) bool {
	for _, value := range values {
		if value == want {
			return true
		}
	}
	return false
}

func TestRuntimeHostBuildsAgentsFromIOCConfig(t *testing.T) {
	models := map[string]*fakeModel{}
	builder := func(_ context.Context, spec *einoioc.ChatConfig) (model.AgenticModel, error) {
		if spec == nil {
			return nil, fmt.Errorf("missing model spec")
		}
		m := &fakeModel{name: spec.Model}
		models[spec.Model] = m
		return m, nil
	}
	host := &agentioc.RuntimeHost{ModelBuilder: builder}
	cfg := "eino:\n" +
		"  agents:\n" +
		"    definitions:\n" +
		"      - id: one\n" +
		"        instruction: instruction one\n" +
		"        tools: [tool_one]\n" +
		"        model:\n" +
		"          model: model-one\n" +
		"      - id: two\n" +
		"        instruction: instruction two\n" +
		"        tools: [tool_two]\n" +
		"        model:\n" +
		"          model: model-two\n"
	a, err := ioc.Run(
		app.SetComponents(host, &toolOne{fakeTool{name: "tool_one"}}, &toolTwo{fakeTool{name: "tool_two"}}),
		app.SetConfigLoader(loader.NewRawLoader([]byte(cfg))),
	)
	if err != nil {
		t.Fatalf("ioc.Run: %v", err)
	}
	defer a.Close()
	if host.Runtime == nil || host.Registry == nil {
		t.Fatal("RuntimeHost did not expose Runtime/Registry")
	}
	if got := strings.Join(host.Registry.IDs(), ","); got != "one,two" {
		t.Fatalf("IDs = %q", got)
	}

	ctx := context.Background()
	if err := host.Runtime.Run(ctx, &kernel.Request{ID: "r1", AgentID: "one", Messages: []*schema.AgenticMessage{schema.UserAgenticMessage("hello one")}}, func(kernel.Event) error { return nil }); err != nil {
		t.Fatalf("run one: %v", err)
	}
	one := models["model-one"]
	if one == nil || len(one.calls) != 1 {
		t.Fatalf("model-one calls = %+v", one)
	}
	if got := systemText(one.calls[0]); !strings.Contains(got, "instruction one") {
		t.Fatalf("one instruction = %q", got)
	}
	if !contains(one.toolNames[0], "tool_one") || contains(one.toolNames[0], "tool_two") {
		t.Fatalf("one tools = %v", one.toolNames[0])
	}

	if err := host.Runtime.Run(ctx, &kernel.Request{ID: "r2", AgentID: "two", Messages: []*schema.AgenticMessage{schema.UserAgenticMessage("hello two")}}, func(kernel.Event) error { return nil }); err != nil {
		t.Fatalf("run two: %v", err)
	}
	two := models["model-two"]
	if two == nil || len(two.calls) != 1 {
		t.Fatalf("model-two calls = %+v", two)
	}
	if got := systemText(two.calls[0]); !strings.Contains(got, "instruction two") {
		t.Fatalf("two instruction = %q", got)
	}
	if !contains(two.toolNames[0], "tool_two") || contains(two.toolNames[0], "tool_one") {
		t.Fatalf("two tools = %v", two.toolNames[0])
	}
	if err := host.Runtime.Run(ctx, &kernel.Request{ID: "r3", Messages: []*schema.AgenticMessage{schema.UserAgenticMessage("no agent")}}, func(kernel.Event) error { return nil }); err == nil {
		t.Fatal("expected error when AgentID is missing with multiple agents")
	}
}
