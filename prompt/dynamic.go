package prompt

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"text/template"
	"time"

	"github.com/cloudwego/eino/adk"
	"github.com/cloudwego/eino/components/model"
	"github.com/cloudwego/eino/schema"
	"github.com/go-kid/eino-ioc/contextmeter"
)

// DynamicConfig configures Dynamic. Text is a Go text/template rendered for every
// model call. Role is "user" (default) or "system". The rendered block is
// wrapped in <dynamic_context>...</dynamic_context> and appended as a new tail
// message; the original input slice and agent state are not modified.
type DynamicConfig struct {
	Text string `yaml:"text" json:"text"`
	Role string `yaml:"role" json:"role"`
}

// DynamicData is the template data for a dynamic prompt.
type DynamicData struct {
	Now time.Time
	contextmeter.Snapshot
}

// Dynamic is the dynamic prompt plugin. It uses WrapModel so the generated
// message exists only for the model call and is placed at the tail of input.
type Dynamic struct {
	adk.TypedBaseChatModelAgentMiddleware[*schema.AgenticMessage]
	Meter  *contextmeter.Meter `wire:",required=false"`
	Config *DynamicConfig      `prefix:"eino.prompt.dynamic,required=false"`
	// Now overrides the clock (mainly for tests). Defaults to time.Now.
	Now func() time.Time `yaml:"-" json:"-"`

	tmpl  *template.Template
	meter *contextmeter.Meter
	role  string
}

// AfterPropertiesSet compiles the dynamic prompt template.
func (d *Dynamic) AfterPropertiesSet() error {
	if d == nil {
		return errors.New("prompt: nil Dynamic")
	}
	var cfg DynamicConfig
	if d.Config != nil {
		cfg = *d.Config
	}
	if strings.TrimSpace(cfg.Text) == "" {
		return errors.New("prompt: Dynamic requires eino.prompt.dynamic.text")
	}
	tmpl, err := template.New("dynamic_prompt").Parse(cfg.Text)
	if err != nil {
		return fmt.Errorf("prompt: parse dynamic template: %w", err)
	}
	d.role = strings.ToLower(strings.TrimSpace(cfg.Role))
	if d.role == "" {
		d.role = "user"
	}
	if d.role != "user" && d.role != "system" {
		return fmt.Errorf("prompt: Dynamic role must be user or system, got %q", cfg.Role)
	}
	d.tmpl = tmpl
	d.meter = d.Meter
	if d.meter == nil {
		d.meter = &contextmeter.Meter{}
	}
	return d.meter.AfterPropertiesSet()
}

// WrapModel returns a model wrapper that appends one dynamic message to a copy
// of the model input for every Generate/Stream call.
func (d *Dynamic) WrapModel(ctx context.Context, m model.BaseModel[*schema.AgenticMessage], _ *adk.TypedModelContext[*schema.AgenticMessage]) (model.BaseModel[*schema.AgenticMessage], error) {
	if d == nil || d.tmpl == nil {
		return nil, errors.New("prompt: Dynamic is not initialized")
	}
	return &dynamicModel{next: m, dynamic: d}, nil
}

type dynamicModel struct {
	next    model.BaseModel[*schema.AgenticMessage]
	dynamic *Dynamic
}

func (m *dynamicModel) Generate(ctx context.Context, in []*schema.AgenticMessage, opts ...model.Option) (*schema.AgenticMessage, error) {
	out, err := m.dynamic.decorate(ctx, in, opts...)
	if err != nil {
		return nil, err
	}
	return m.next.Generate(ctx, out, opts...)
}

func (m *dynamicModel) Stream(ctx context.Context, in []*schema.AgenticMessage, opts ...model.Option) (*schema.StreamReader[*schema.AgenticMessage], error) {
	out, err := m.dynamic.decorate(ctx, in, opts...)
	if err != nil {
		return nil, err
	}
	return m.next.Stream(ctx, out, opts...)
}

func (d *Dynamic) decorate(ctx context.Context, in []*schema.AgenticMessage, opts ...model.Option) ([]*schema.AgenticMessage, error) {
	common := model.GetCommonOptions(&model.Options{}, opts...)
	snap := d.meter.Snapshot(in, common.Tools)
	now := time.Now()
	if d.Now != nil {
		now = d.Now()
	}
	var b strings.Builder
	if err := d.tmpl.Execute(&b, DynamicData{Now: now, Snapshot: snap}); err != nil {
		return nil, fmt.Errorf("prompt: render dynamic prompt: %w", err)
	}
	text := strings.TrimSpace(b.String())
	if text == "" {
		return in, nil
	}
	text = "<dynamic_context>\n" + text + "\n</dynamic_context>"
	var msg *schema.AgenticMessage
	if d.role == "system" {
		msg = schema.SystemAgenticMessage(text)
	} else {
		msg = schema.UserAgenticMessage(text)
	}
	out := make([]*schema.AgenticMessage, 0, len(in)+1)
	out = append(out, in...)
	out = append(out, msg)
	return out, nil
}
