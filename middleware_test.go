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

func TestModelPostProcessorWrapsChatModel(t *testing.T) {
	ts := chatStub(t, nil)
	defer ts.Close()

	root := &ChatRoot{}
	pp := einoioc.NewModelPostProcessor(func(next model.AgenticModel) model.AgenticModel {
		return einoioc.NewCountingModel(next)
	})
	a, err := ioc.Run(
		app.SetComponents(root, &einoioc.ChatModelComponent{}, pp),
		app.SetConfigLoader(loader.NewRawLoader(chatConfigYAML(ts.URL))),
	)
	if err != nil {
		t.Fatalf("ioc.Run: %v", err)
	}
	defer a.Close()

	cm, ok := root.Model.(*einoioc.CountingModel)
	if !ok {
		t.Fatalf("post-processor did not wrap the model: %T", root.Model)
	}
	for i := 0; i < 2; i++ {
		if _, err := cm.Generate(context.Background(), []*schema.AgenticMessage{schema.UserAgenticMessage("hi")}); err != nil {
			t.Fatal(err)
		}
	}
	if cm.Calls() != 2 {
		t.Fatalf("calls = %d, want 2", cm.Calls())
	}
}
