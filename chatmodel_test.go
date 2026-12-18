package einoioc_test

import (
	"context"
	"testing"

	"github.com/cloudwego/eino/components/model"
	"github.com/cloudwego/eino/schema"
	"github.com/go-kid/ioc"
	"github.com/go-kid/ioc/app"
	"github.com/go-kid/ioc/configure/loader"

	"github.com/go-kid/eino-ioc"
)

type ChatRoot struct {
	Model model.AgenticModel "wire:\"\""
}

func TestChatModelComponentWiredByIOC(t *testing.T) {
	var got map[string]any
	ts := chatStub(t, &got)
	defer ts.Close()

	root := &ChatRoot{}
	comp := &einoioc.ChatModelComponent{}
	a, err := ioc.Run(
		app.SetComponents(root, comp),
		app.SetConfigLoader(loader.NewRawLoader(chatConfigYAML(ts.URL))),
	)
	if err != nil {
		t.Fatalf("ioc.Run: %v", err)
	}
	defer a.Close()

	if root.Model == nil {
		t.Fatal("model.AgenticModel was not injected")
	}
	if comp.AgenticModel == nil {
		t.Fatal("ChatModelComponent AfterPropertiesSet did not build a model")
	}
	msg, err := root.Model.Generate(context.Background(), []*schema.AgenticMessage{schema.UserAgenticMessage("hi")})
	if err != nil {
		t.Fatalf("Generate: %v", err)
	}
	if agenticText(msg) != "stub answer" {
		t.Fatalf("content = %q", agenticText(msg))
	}
	if got["model"] != "MiniMax-M4" || got["reasoning_effort"] != "low" || got["max_completion_tokens"] != float64(64) {
		t.Fatalf("request body = %v", got)
	}
}
