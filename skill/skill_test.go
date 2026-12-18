package skill_test

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"github.com/cloudwego/eino/components/model"
	"github.com/cloudwego/eino/schema"
	"github.com/go-kid/ioc"
	"github.com/go-kid/ioc/app"
	"github.com/go-kid/ioc/configure/loader"

	"github.com/go-kid/eino-ioc/kernel"
	"github.com/go-kid/eino-ioc/loop/adkchat"
	"github.com/go-kid/eino-ioc/skill"
)

func writeSkill(t *testing.T, base, dir, name, description, body string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Join(base, dir), 0o755); err != nil {
		t.Fatal(err)
	}
	content := fmt.Sprintf("---\nname: %s\ndescription: %s\n---\n\n%s\n", name, description, body)
	if err := os.WriteFile(filepath.Join(base, dir, "SKILL.md"), []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
}

func TestDirBackendListAndGet(t *testing.T) {
	ctx := context.Background()
	base := t.TempDir()
	writeSkill(t, base, "beta", "beta-skill", "beta description", "Beta body")
	writeSkill(t, base, "alpha", "alpha-skill", "alpha description", "Alpha body")
	if err := os.MkdirAll(filepath.Join(base, "not-a-skill"), 0o755); err != nil {
		t.Fatal(err)
	}
	backend, err := skill.NewDirBackend(base)
	if err != nil {
		t.Fatal(err)
	}
	list, err := backend.List(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if len(list) != 2 || list[0].Name != "alpha-skill" || list[1].Name != "beta-skill" {
		t.Fatalf("list = %+v", list)
	}
	if list[0].Description != "alpha description" {
		t.Fatalf("description = %q", list[0].Description)
	}
	sk, err := backend.Get(ctx, "alpha-skill")
	if err != nil {
		t.Fatal(err)
	}
	if sk.Content != "Alpha body" {
		t.Fatalf("content = %q", sk.Content)
	}
	if want := filepath.Join(base, "alpha"); sk.BaseDirectory != want {
		t.Fatalf("base directory = %q, want %q", sk.BaseDirectory, want)
	}
	if _, err := backend.Get(ctx, "missing"); err == nil {
		t.Fatal("expected error for missing skill")
	}
}

func TestDirBackendMultipleDirsAndErrors(t *testing.T) {
	ctx := context.Background()
	d1, d2 := t.TempDir(), t.TempDir()
	writeSkill(t, d1, "one", "one", "first", "One body")
	writeSkill(t, d2, "two", "two", "second", "Two body")
	backend, err := skill.NewDirBackend(d1, d2)
	if err != nil {
		t.Fatal(err)
	}
	list, err := backend.List(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if len(list) != 2 || list[0].Name != "one" || list[1].Name != "two" {
		t.Fatalf("list = %+v", list)
	}

	writeSkill(t, d2, "dup", "one", "duplicate", "Dup body")
	if _, err := backend.List(ctx); err == nil || !strings.Contains(err.Error(), "duplicate") {
		t.Fatalf("duplicate error = %v", err)
	}
	if _, err := skill.NewDirBackend(filepath.Join(d1, "missing")); err == nil {
		t.Fatal("expected error for missing directory")
	}
	if _, err := skill.NewDirBackend(); err == nil {
		t.Fatal("expected error for empty directory list")
	}
}

func TestDirBackendRejectsMalformedSkillFiles(t *testing.T) {
	ctx := context.Background()
	base := t.TempDir()
	dir := filepath.Join(base, "broken")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "SKILL.md"), []byte("no frontmatter"), 0o644); err != nil {
		t.Fatal(err)
	}
	backend, err := skill.NewDirBackend(base)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := backend.List(ctx); err == nil {
		t.Fatal("expected malformed frontmatter error")
	}
	if err := (&skill.Component{}).AfterPropertiesSet(ctx); err == nil {
		t.Fatal("expected backend-required error")
	}
}

type captureModel struct {
	mu        sync.Mutex
	calls     int
	msgs      []*schema.AgenticMessage
	tools     []string
	toolDescs map[string]string
}

func (m *captureModel) Generate(_ context.Context, in []*schema.AgenticMessage, opts ...model.Option) (*schema.AgenticMessage, error) {
	o := model.GetCommonOptions(&model.Options{}, opts...)
	m.mu.Lock()
	defer m.mu.Unlock()
	m.calls++
	m.msgs = append([]*schema.AgenticMessage(nil), in...)
	m.tools = m.tools[:0]
	m.toolDescs = make(map[string]string)
	for _, ti := range o.Tools {
		if ti != nil {
			m.tools = append(m.tools, ti.Name)
			m.toolDescs[ti.Name] = ti.Desc
		}
	}
	return &schema.AgenticMessage{
		Role:          schema.AgenticRoleTypeAssistant,
		ContentBlocks: []*schema.ContentBlock{schema.NewContentBlock(&schema.AssistantGenText{Text: "ok"})},
	}, nil
}

func (m *captureModel) Stream(ctx context.Context, in []*schema.AgenticMessage, opts ...model.Option) (*schema.StreamReader[*schema.AgenticMessage], error) {
	msg, err := m.Generate(ctx, in, opts...)
	if err != nil {
		return nil, err
	}
	return schema.StreamReaderFromArray([]*schema.AgenticMessage{msg}), nil
}

func allText(msg *schema.AgenticMessage) string {
	if msg == nil {
		return ""
	}
	var b strings.Builder
	for _, block := range msg.ContentBlocks {
		if block == nil {
			continue
		}
		if block.UserInputText != nil {
			b.WriteString(block.UserInputText.Text)
		}
		if block.AssistantGenText != nil {
			b.WriteString(block.AssistantGenText.Text)
		}
	}
	return b.String()
}

type skillHost struct {
	Loop    kernel.Loop `wire:""`
	Runtime kernel.Runtime
}

func (h *skillHost) AfterPropertiesSet(ctx context.Context) error {
	rt, err := h.Loop.Build(ctx)
	if err != nil {
		return err
	}
	h.Runtime = rt
	return nil
}

func TestSkillComponentAddsInstructionAndToolToLoop(t *testing.T) {
	ctx := context.Background()
	base := t.TempDir()
	writeSkill(t, base, "calc", "calc-skill", "Use this for arithmetic", "# Calc\nUse the add tool.")

	cm := &captureModel{}
	host := &skillHost{}
	cfg := fmt.Sprintf("eino:\n  loop:\n    agent_name: skill-test\n    instruction: Base instruction.\n  skill:\n    dirs:\n      - %s\n", filepath.ToSlash(base))
	a, err := ioc.Run(
		app.SetComponents(host, cm, &adkchat.Loop{}, &skill.Component{}),
		app.SetConfigLoader(loader.NewRawLoader([]byte(cfg))),
	)
	if err != nil {
		t.Fatalf("ioc.Run: %v", err)
	}
	defer a.Close()
	if host.Runtime == nil {
		t.Fatal("loop plugin did not build a runtime")
	}
	if err := host.Runtime.Run(ctx, &kernel.Request{Messages: []*schema.AgenticMessage{schema.UserAgenticMessage("hello")}}, func(kernel.Event) error { return nil }); err != nil {
		t.Fatalf("Run: %v", err)
	}

	cm.mu.Lock()
	defer cm.mu.Unlock()
	if cm.calls == 0 {
		t.Fatal("model was not called")
	}
	var hasSkillTool bool
	for _, name := range cm.tools {
		if name == "skill" {
			hasSkillTool = true
		}
	}
	if !hasSkillTool {
		t.Fatalf("tools = %v, want skill tool injected by middleware", cm.tools)
	}
	if desc := cm.toolDescs["skill"]; !strings.Contains(desc, "calc-skill") {
		t.Fatalf("skill tool description does not list the backend skill: %q", desc)
	}
	var prompt strings.Builder
	for _, msg := range cm.msgs {
		prompt.WriteString(allText(msg))
	}
	if !strings.Contains(prompt.String(), "Base instruction.") || !strings.Contains(prompt.String(), "Skills System") {
		t.Fatalf("model input missing base instruction or skill prompt: %q", prompt.String())
	}
}
