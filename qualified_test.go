package einoioc_test

import (
	"context"
	"testing"

	"github.com/cloudwego/eino/components/model"
	"github.com/cloudwego/eino/schema"
	"github.com/go-kid/ioc"
	"github.com/go-kid/ioc/app"

	"github.com/go-kid/eino-ioc"
)

type ModelChoice struct {
	Fast model.BaseChatModel   "wire:\",qualifier=fast\""
	Deep model.BaseChatModel   "wire:\",qualifier=deep\""
	All  []model.BaseChatModel "wire:\"\""
}

func TestQualifiedModelSelection(t *testing.T) {
	fast := einoioc.NewQualifiedModel(&stubModel{reply: "fast-reply"}, "fast")
	deep := einoioc.NewQualifiedModel(&stubModel{reply: "deep-reply"}, "deep")
	choice := &ModelChoice{}
	a, err := ioc.Run(app.SetComponents(choice, fast, deep))
	if err != nil {
		t.Fatalf("ioc.Run: %v", err)
	}
	defer a.Close()

	if choice.Fast != fast || choice.Deep != deep {
		t.Fatalf("qualifier injection mismatch: fast=%v deep=%v", choice.Fast == fast, choice.Deep == deep)
	}
	if len(choice.All) != 2 {
		t.Fatalf("all models = %d, want 2", len(choice.All))
	}
	msg, err := choice.Fast.Generate(context.Background(), []*schema.Message{schema.UserMessage("hi")})
	if err != nil || msg.Content != "fast-reply" {
		t.Fatalf("fast.Generate = %v, %v", msg, err)
	}
	msg, err = choice.Deep.Generate(context.Background(), []*schema.Message{schema.UserMessage("hi")})
	if err != nil || msg.Content != "deep-reply" {
		t.Fatalf("deep.Generate = %v, %v", msg, err)
	}
}
