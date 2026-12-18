package prompt_test

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/cloudwego/eino/adk"
	"github.com/cloudwego/eino/components/model"
	"github.com/cloudwego/eino/schema"
	"github.com/go-kid/eino-ioc/contextmeter"
	"github.com/go-kid/eino-ioc/prompt"
)

func TestStaticBeforeAgentAppendsTextAndFile(t *testing.T) {
	dir := t.TempDir()
	file := filepath.Join(dir, "rules.md")
	if err := os.WriteFile(file, []byte("file rules"), 0o644); err != nil {
		t.Fatal(err)
	}
	p := &prompt.Static{Config: &prompt.StaticConfig{Text: "inline rules", File: file}}
	if err := p.AfterPropertiesSet(); err != nil {
		t.Fatal(err)
	}
	runCtx := &adk.ChatModelAgentContext{Instruction: "base instruction"}
	if _, got, err := p.BeforeAgent(context.Background(), runCtx); err != nil {
		t.Fatal(err)
	} else if got.Instruction != "base instruction\n\ninline rules\n\nfile rules" {
		t.Fatalf("instruction = %q", got.Instruction)
	}
	if err := (&prompt.Static{}).AfterPropertiesSet(); err == nil {
		t.Fatal("expected error for empty Static")
	}
}

type captureModel struct {
	in  []*schema.AgenticMessage
	err error
}

func (m *captureModel) Generate(_ context.Context, in []*schema.AgenticMessage, _ ...model.Option) (*schema.AgenticMessage, error) {
	m.in = append([]*schema.AgenticMessage(nil), in...)
	return &schema.AgenticMessage{Role: schema.AgenticRoleTypeAssistant, ContentBlocks: []*schema.ContentBlock{schema.NewContentBlock(&schema.AssistantGenText{Text: "ok"})}}, nil
}

func (m *captureModel) Stream(ctx context.Context, in []*schema.AgenticMessage, opts ...model.Option) (*schema.StreamReader[*schema.AgenticMessage], error) {
	msg, err := m.Generate(ctx, in, opts...)
	if err != nil {
		return nil, err
	}
	return schema.StreamReaderFromArray([]*schema.AgenticMessage{msg}), nil
}

func messageText(msg *schema.AgenticMessage) string {
	var b strings.Builder
	for _, block := range msg.ContentBlocks {
		if block.UserInputText != nil {
			b.WriteString(block.UserInputText.Text)
		}
		if block.AssistantGenText != nil {
			b.WriteString(block.AssistantGenText.Text)
		}
	}
	return b.String()
}

func TestDynamicWrapModelAppendsTailMessageWithoutMutatingInput(t *testing.T) {
	fixed := time.Date(2026, 12, 19, 3, 4, 5, 0, time.UTC)
	meter := &contextmeter.Meter{Window: 1000, Estimate: func([]*schema.AgenticMessage, []*schema.ToolInfo) int { return 500 }}
	d := &prompt.Dynamic{
		Meter:  meter,
		Config: &prompt.DynamicConfig{Text: "now={{.Now.Format \"15:04\"}} used={{.Used}} window={{.Window}} pct={{printf \"%.1f\" .UsedPercent}}"},
		Now:    func() time.Time { return fixed },
	}
	if err := d.AfterPropertiesSet(); err != nil {
		t.Fatal(err)
	}
	inner := &captureModel{}
	wrapped, err := d.WrapModel(context.Background(), inner, &adk.TypedModelContext[*schema.AgenticMessage]{})
	if err != nil {
		t.Fatal(err)
	}
	original := []*schema.AgenticMessage{schema.SystemAgenticMessage("stable"), schema.UserAgenticMessage("hello")}
	if _, err := wrapped.Generate(context.Background(), original, model.WithTools([]*schema.ToolInfo{{Name: "add"}})); err != nil {
		t.Fatal(err)
	}
	if len(original) != 2 || len(inner.in) != 3 {
		t.Fatalf("original=%d wrapped=%d", len(original), len(inner.in))
	}
	if inner.in[0].Role != schema.AgenticRoleTypeSystem || inner.in[1].Role != schema.AgenticRoleTypeUser {
		t.Fatalf("prefix changed: %+v", inner.in[:2])
	}
	last := inner.in[2]
	if last.Role != schema.AgenticRoleTypeUser {
		t.Fatalf("dynamic role = %q", last.Role)
	}
	text := messageText(last)
	for _, want := range []string{"<dynamic_context>", "now=03:04", "used=500", "window=1000", "pct=50.0", "</dynamic_context>"} {
		if !strings.Contains(text, want) {
			t.Fatalf("dynamic text %q missing %q", text, want)
		}
	}
}

func TestDynamicValidationAndSystemRole(t *testing.T) {
	if err := (&prompt.Dynamic{}).AfterPropertiesSet(); err == nil {
		t.Fatal("expected error for empty dynamic prompt")
	}
	bad := &prompt.Dynamic{Config: &prompt.DynamicConfig{Text: "x", Role: "assistant"}}
	if err := bad.AfterPropertiesSet(); err == nil {
		t.Fatal("expected error for bad role")
	}
	d := &prompt.Dynamic{Config: &prompt.DynamicConfig{Text: "static dynamic", Role: "system"}}
	if err := d.AfterPropertiesSet(); err != nil {
		t.Fatal(err)
	}
	inner := &captureModel{}
	wrapped, _ := d.WrapModel(context.Background(), inner, &adk.TypedModelContext[*schema.AgenticMessage]{})
	if _, err := wrapped.Generate(context.Background(), []*schema.AgenticMessage{schema.UserAgenticMessage("hi")}); err != nil {
		t.Fatal(err)
	}
	if inner.in[len(inner.in)-1].Role != schema.AgenticRoleTypeSystem {
		t.Fatalf("role = %q", inner.in[len(inner.in)-1].Role)
	}
}
