package adkchat_test

import (
	"context"
	"strings"
	"testing"

	"github.com/cloudwego/eino/components/model"
	"github.com/cloudwego/eino/schema"
	"github.com/go-kid/ioc"
	"github.com/go-kid/ioc/app"
	"github.com/go-kid/ioc/configure/loader"

	"github.com/go-kid/eino-ioc/kernel"
	"github.com/go-kid/eino-ioc/loop/adkchat"
)

type stubModel struct {
	reply string
}

func replyMessage(text string) *schema.AgenticMessage {
	return &schema.AgenticMessage{
		Role:          schema.AgenticRoleTypeAssistant,
		ContentBlocks: []*schema.ContentBlock{schema.NewContentBlock(&schema.AssistantGenText{Text: text})},
	}
}

func (s *stubModel) Generate(_ context.Context, _ []*schema.AgenticMessage, _ ...model.Option) (*schema.AgenticMessage, error) {
	return replyMessage(s.reply), nil
}

func (s *stubModel) Stream(_ context.Context, _ []*schema.AgenticMessage, _ ...model.Option) (*schema.StreamReader[*schema.AgenticMessage], error) {
	return schema.StreamReaderFromArray([]*schema.AgenticMessage{replyMessage(s.reply)}), nil
}

type consumer struct {
	Loop    kernel.Loop `wire:""`
	Runtime kernel.Runtime
}

func (c *consumer) AfterPropertiesSet(ctx context.Context) error {
	rt, err := c.Loop.Build(ctx)
	if err != nil {
		return err
	}
	c.Runtime = rt
	return nil
}

func TestADKChatLoopIsAPlugin(t *testing.T) {
	root := &consumer{}
	a, err := ioc.Run(
		app.SetComponents(root, &adkchat.Loop{}, &stubModel{reply: "hello from loop"}),
		app.SetConfigLoader(loader.NewRawLoader([]byte("eino:\n  loop:\n    agent_name: test-agent\n    instruction: be brief\n    enable_streaming: false\n"))),
	)
	if err != nil {
		t.Fatalf("ioc.Run: %v", err)
	}
	defer a.Close()
	if root.Loop == nil {
		t.Fatal("kernel.Loop was not injected; adkchat.Loop must be discovered as a plugin")
	}
	if got := root.Loop.Name(); got != adkchat.PluginName {
		t.Fatalf("loop name = %q, want %q", got, adkchat.PluginName)
	}

	var text strings.Builder
	err = root.Runtime.Run(context.Background(), &kernel.Request{
		Messages: []*schema.AgenticMessage{schema.UserAgenticMessage("hi")},
	}, func(ev kernel.Event) error {
		if ev.Type == kernel.EventMessage && ev.Message != nil {
			for _, block := range ev.Message.ContentBlocks {
				if block.AssistantGenText != nil {
					text.WriteString(block.AssistantGenText.Text)
				}
			}
		}
		return nil
	})
	if err != nil {
		t.Fatalf("Runtime.Run: %v", err)
	}
	if text.String() != "hello from loop" {
		t.Fatalf("reply = %q", text.String())
	}
}

func TestADKChatLoopRequiresModel(t *testing.T) {
	if _, err := (&adkchat.Loop{}).Build(context.Background()); err == nil {
		t.Fatal("expected error when no model is injected")
	}
}

type qualifiedConsumer struct {
	Loop kernel.Loop `wire:",qualifier=adk-chat"`
}

func TestADKChatLoopQualifierAndOptionalConfig(t *testing.T) {
	root := &qualifiedConsumer{}
	a, err := ioc.Run(app.SetComponents(root, &adkchat.Loop{}, &stubModel{reply: "no config"}))
	if err != nil {
		t.Fatalf("ioc.Run without eino.loop config: %v", err)
	}
	defer a.Close()
	if root.Loop == nil {
		t.Fatal("qualified kernel.Loop was not injected")
	}
	rt, err := root.Loop.Build(context.Background())
	if err != nil {
		t.Fatalf("Build: %v", err)
	}
	if err := rt.Run(context.Background(), &kernel.Request{Messages: []*schema.AgenticMessage{schema.UserAgenticMessage("hi")}}, func(kernel.Event) error { return nil }); err != nil {
		t.Fatalf("Run: %v", err)
	}
}
