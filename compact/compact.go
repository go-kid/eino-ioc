// Package compact implements context-window compaction as an Eino
// ChatModelAgent middleware.
//
// At the soft threshold (default 70%) the compact_context tool becomes visible
// and a dynamic notice tells the model it may call it; at the hard threshold
// (default 90%) a hidden notice requires the model to call it. The tool takes
// the handoff document as its argument. Before the next model node, the
// middleware replaces state.Messages with the handoff (+ a verbatim transcript
// of user messages by default) and signals session.Plugin to persist one
// messages_replaced event. This all happens inside the same ReAct loop.
package compact

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"sync"
	"time"

	"github.com/cloudwego/eino/adk"
	"github.com/cloudwego/eino/components/model"
	"github.com/cloudwego/eino/components/tool"
	"github.com/cloudwego/eino/components/tool/utils"
	"github.com/cloudwego/eino/schema"
	"github.com/go-kid/eino-ioc/contextmeter"
	"github.com/go-kid/eino-ioc/session"
)

const (
	// DefaultSoftThreshold enables the proactive compact_context hint.
	DefaultSoftThreshold = 0.70
	// DefaultHardThreshold forces compaction at the next model node.
	DefaultHardThreshold = 0.90
	// DefaultToolName is the name of the compact tool.
	DefaultToolName = "compact_context"

	extraCompactedKey    = "eino_ioc_compacted"
	extraUserMessagesKey = "eino_ioc_user_messages"
)

// Trigger says what initiated a compaction.
type Trigger string

const (
	// TriggerTool means the model called compact_context proactively.
	TriggerTool Trigger = "tool"
	// TriggerThreshold means the hard threshold injected the mandatory instruction.
	TriggerThreshold Trigger = "threshold"
)

// Report is emitted to Auditor components after a handoff has been applied.
// The default flow is user-invisible; this is the audit surface for logs/traces.
type Report struct {
	SessionID        string
	Trigger          Trigger
	Handoff          string
	UserTranscript   string
	WindowTokens     int
	UsedTokens       int
	UsedPercent      float64
	ReplacedMessages int
	Timestamp        time.Time
}

// Auditor receives a Report after each compaction. Implementations must not
// block the run for long and should not return errors (log/export if needed).
type Auditor interface {
	OnCompaction(ctx context.Context, report Report)
}

// AuditorFunc adapts a function to Auditor.
type AuditorFunc func(ctx context.Context, report Report)

// OnCompaction implements Auditor.
func (f AuditorFunc) OnCompaction(ctx context.Context, report Report) { f(ctx, report) }

// Config is the optional ioc config subtree, bound from "eino.compact".
// Thresholds may be fractions (0.7) or percentages (70); zero uses defaults.
type Config struct {
	SoftThreshold       float64 `yaml:"soft_threshold" json:"soft_threshold"`
	HardThreshold       float64 `yaml:"hard_threshold" json:"hard_threshold"`
	IncludeUserMessages *bool   `yaml:"include_user_messages" json:"include_user_messages"`
	ToolName            string  `yaml:"tool_name" json:"tool_name"`
}

type resolvedConfig struct {
	soft                float64
	hard                float64
	includeUserMessages bool
	toolName            string
}

// Component is an ioc component implementing the typed ChatModelAgentMiddleware
// for *schema.AgenticMessage. Add it to adkchat.Loop.Handlers.
//
// Meter (context window, default 300k) is optional and shared with
// prompt.Dynamic; when absent a default meter is used. Auditors are optional
// ioc components used for audit logging/tracing.
type Component struct {
	adk.TypedBaseChatModelAgentMiddleware[*schema.AgenticMessage]
	Meter    *contextmeter.Meter `wire:",required=false"`
	Auditors []Auditor           `wire:",required=false"`
	Config   *Config             `prefix:"eino.compact,required=false"`

	cfg         resolvedConfig
	meter       *contextmeter.Meter
	tool        tool.InvokableTool
	toolInfo    *schema.ToolInfo
	initialized bool
}

type compactInput struct {
	Handoff string `json:"handoff" jsonschema_description:"Complete handoff document that will replace the earlier conversation before the next model call."`
}

type pendingHandoff struct {
	handoff  string
	trigger  Trigger
	snapshot contextmeter.Snapshot
}

type compactStateKey struct{}

type runState struct {
	mu        sync.Mutex
	pending   *pendingHandoff
	compacted bool
	forced    bool
	snapshot  contextmeter.Snapshot
	notice    string
}

func compactStateFromContext(ctx context.Context) *runState {
	st, _ := ctx.Value(compactStateKey{}).(*runState)
	return st
}

func (s *runState) setSnapshot(snap contextmeter.Snapshot) {
	s.mu.Lock()
	s.snapshot = snap
	s.mu.Unlock()
}

func (s *runState) getSnapshot() contextmeter.Snapshot {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.snapshot
}

func (s *runState) setNotice(notice string, forced bool) {
	s.mu.Lock()
	s.notice = notice
	s.forced = forced
	s.mu.Unlock()
}

func (s *runState) takeNotice() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	notice := s.notice
	s.notice = ""
	return notice
}

func (s *runState) isForced() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.forced
}

func (s *runState) isCompacted() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.compacted
}

func (s *runState) markCompacted() {
	s.mu.Lock()
	s.compacted = true
	s.forced = false
	s.notice = ""
	s.mu.Unlock()
}

func (s *runState) beginPending(doc string, trigger Trigger, snap contextmeter.Snapshot) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.pending != nil {
		return errors.New("compact_context: a compaction is already pending for the next model call")
	}
	if s.compacted {
		return errors.New("compact_context: context was already compacted in this run")
	}
	s.pending = &pendingHandoff{handoff: doc, trigger: trigger, snapshot: snap}
	return nil
}

func (s *runState) takePending() *pendingHandoff {
	s.mu.Lock()
	defer s.mu.Unlock()
	p := s.pending
	s.pending = nil
	return p
}

func normalizeThreshold(v, def float64) float64 {
	if v <= 0 {
		return def
	}
	if v > 1 {
		return v / 100
	}
	return v
}

func (c *Component) resolveConfig() (resolvedConfig, error) {
	var in Config
	if c.Config != nil {
		in = *c.Config
	}
	soft := normalizeThreshold(in.SoftThreshold, DefaultSoftThreshold)
	hard := normalizeThreshold(in.HardThreshold, DefaultHardThreshold)
	if soft <= 0 || soft >= 1 || hard <= 0 || hard > 1 {
		return resolvedConfig{}, fmt.Errorf("compact: thresholds must be in (0,1] (or percentages), got soft=%v hard=%v", soft, hard)
	}
	if soft >= hard {
		return resolvedConfig{}, fmt.Errorf("compact: soft threshold %v must be lower than hard threshold %v", soft, hard)
	}
	include := true
	if in.IncludeUserMessages != nil {
		include = *in.IncludeUserMessages
	}
	toolName := strings.TrimSpace(in.ToolName)
	if toolName == "" {
		toolName = DefaultToolName
	}
	return resolvedConfig{soft: soft, hard: hard, includeUserMessages: include, toolName: toolName}, nil
}

// AfterPropertiesSet validates config, builds the compact_context tool and
// prepares middleware state.
func (c *Component) AfterPropertiesSet() error {
	if c == nil {
		return errors.New("compact: nil Component")
	}
	cfg, err := c.resolveConfig()
	if err != nil {
		return err
	}
	c.cfg = cfg
	c.meter = c.Meter
	if c.meter == nil {
		c.meter = &contextmeter.Meter{}
	}
	if err := c.meter.AfterPropertiesSet(); err != nil {
		return err
	}
	t, err := utils.InferTool(c.cfg.toolName,
		"Save a handoff document for context compaction. Call only when instructed by the context budget notice or when the context is getting full. The handoff replaces the earlier conversation before the next model call.",
		func(ctx context.Context, in *compactInput) (string, error) {
			return c.handleCompactTool(ctx, in)
		})
	if err != nil {
		return fmt.Errorf("compact: build tool: %w", err)
	}
	info, err := t.Info(context.Background())
	if err != nil {
		return fmt.Errorf("compact: tool info: %w", err)
	}
	c.tool = t
	c.toolInfo = info
	c.initialized = true
	return nil
}

func (c *Component) ensureInitialized(ctx context.Context) error {
	if c.initialized {
		return nil
	}
	return errors.New("compact: Component is not initialized")
}

// BeforeAgent registers the tool with the agent and creates the per-run state.
func (c *Component) BeforeAgent(ctx context.Context, runCtx *adk.ChatModelAgentContext) (context.Context, *adk.ChatModelAgentContext, error) {
	if err := c.ensureInitialized(ctx); err != nil {
		return ctx, runCtx, err
	}
	runCtx.Tools = append(runCtx.Tools, c.tool)
	ctx = context.WithValue(ctx, compactStateKey{}, &runState{})
	return ctx, runCtx, nil
}

func (c *Component) handleCompactTool(ctx context.Context, in *compactInput) (string, error) {
	st := compactStateFromContext(ctx)
	if st == nil {
		return "", errors.New("compact_context: no active compaction state")
	}
	if in == nil || strings.TrimSpace(in.Handoff) == "" {
		return "", errors.New("compact_context: handoff must not be empty")
	}
	trigger := TriggerTool
	if st.isForced() {
		trigger = TriggerThreshold
	}
	if err := st.beginPending(strings.TrimSpace(in.Handoff), trigger, st.getSnapshot()); err != nil {
		return "", err
	}
	return "Handoff recorded. The conversation will be compacted before your next model call; continue the task from the compacted context.", nil
}

// BeforeModelRewriteState triggers compaction and swaps the state messages once
// a compact_context call has recorded a pending handoff.
func (c *Component) BeforeModelRewriteState(ctx context.Context, state *adk.TypedChatModelAgentState[*schema.AgenticMessage], _ *adk.TypedModelContext[*schema.AgenticMessage]) (context.Context, *adk.TypedChatModelAgentState[*schema.AgenticMessage], error) {
	if err := c.ensureInitialized(ctx); err != nil {
		return ctx, state, err
	}
	st := compactStateFromContext(ctx)
	if st == nil {
		st = &runState{}
		ctx = context.WithValue(ctx, compactStateKey{}, st)
	}

	if p := st.takePending(); p != nil {
		conv, report := c.buildCompactedHistory(state.Messages, p)
		system := leadingSystemMessages(state.Messages)
		replaced := make([]*schema.AgenticMessage, 0, len(system)+len(conv))
		replaced = append(replaced, system...)
		replaced = append(replaced, conv...)
		state.Messages = replaced
		if err := session.ReplaceHistory(ctx, conv); err != nil && !errors.Is(err, session.ErrNoSessionRun) {
			return ctx, state, fmt.Errorf("compact: persist replacement: %w", err)
		}
		report.SessionID = session.SessionIDFromContext(ctx)
		report.Timestamp = time.Now()
		st.markCompacted()
		c.emitAudit(ctx, report)
		snap := c.meter.Snapshot(state.Messages, state.ToolInfos)
		st.setSnapshot(snap)
		state.ToolInfos = c.withToolVisibility(state.ToolInfos, false)
		return ctx, state, nil
	}

	snap := c.meter.Snapshot(state.Messages, state.ToolInfos)
	st.setSnapshot(snap)
	compacted := st.isCompacted()
	visible := !compacted && snap.Ratio() >= c.cfg.soft
	state.ToolInfos = c.withToolVisibility(state.ToolInfos, visible)
	switch {
	case compacted:
		st.setNotice("", false)
	case snap.Ratio() >= c.cfg.hard:
		st.setNotice(c.hardNotice(snap), true)
	case snap.Ratio() >= c.cfg.soft:
		st.setNotice(c.softNotice(snap), false)
	default:
		st.setNotice("", false)
	}
	return ctx, state, nil
}

// WrapModel appends the ephemeral compaction notice (if any) to the tail of a
// copy of the model input. The notice is never part of state or session history.
func (c *Component) WrapModel(ctx context.Context, m model.BaseModel[*schema.AgenticMessage], _ *adk.TypedModelContext[*schema.AgenticMessage]) (model.BaseModel[*schema.AgenticMessage], error) {
	if err := c.ensureInitialized(ctx); err != nil {
		return nil, err
	}
	return &noticeModel{next: m, component: c}, nil
}

type noticeModel struct {
	next      model.BaseModel[*schema.AgenticMessage]
	component *Component
}

func (m *noticeModel) withNotice(ctx context.Context, in []*schema.AgenticMessage) []*schema.AgenticMessage {
	st := compactStateFromContext(ctx)
	if st == nil {
		return in
	}
	notice := st.takeNotice()
	if notice == "" {
		return in
	}
	out := make([]*schema.AgenticMessage, 0, len(in)+1)
	out = append(out, in...)
	out = append(out, schema.UserAgenticMessage(notice))
	return out
}

func (m *noticeModel) Generate(ctx context.Context, in []*schema.AgenticMessage, opts ...model.Option) (*schema.AgenticMessage, error) {
	return m.next.Generate(ctx, m.withNotice(ctx, in), opts...)
}

func (m *noticeModel) Stream(ctx context.Context, in []*schema.AgenticMessage, opts ...model.Option) (*schema.StreamReader[*schema.AgenticMessage], error) {
	return m.next.Stream(ctx, m.withNotice(ctx, in), opts...)
}

func (c *Component) withToolVisibility(infos []*schema.ToolInfo, visible bool) []*schema.ToolInfo {
	out := make([]*schema.ToolInfo, 0, len(infos)+1)
	found := false
	for _, ti := range infos {
		if ti == nil {
			continue
		}
		if ti.Name == c.cfg.toolName {
			found = true
			if visible {
				out = append(out, ti)
			}
			continue
		}
		out = append(out, ti)
	}
	if visible && !found && c.toolInfo != nil {
		out = append(out, c.toolInfo)
	}
	return out
}

func (c *Component) softNotice(snap contextmeter.Snapshot) string {
	return fmt.Sprintf("Context budget: %d/%d tokens used (%.1f%%). When you judge the conversation is getting long, you may call %s(handoff) before reaching the %.0f%% hard limit. The handoff argument must be a complete handoff document; the system will replace earlier history with it before your next model call.", snap.Used, snap.Window, snap.UsedPercent, c.cfg.toolName, c.cfg.hard*100)
}

func (c *Component) hardNotice(snap contextmeter.Snapshot) string {
	return fmt.Sprintf("Context budget: %d/%d tokens used (%.1f%%), above the %.0f%% hard limit. You must call the %s tool now with a complete handoff document in the handoff argument. Do not answer the user or call other tools before calling %s. The system will replace earlier history with your handoff before your next model call.", snap.Used, snap.Window, snap.UsedPercent, c.cfg.hard*100, c.cfg.toolName, c.cfg.toolName)
}

func (c *Component) emitAudit(ctx context.Context, report Report) {
	for _, a := range c.Auditors {
		if a != nil {
			a.OnCompaction(ctx, report)
		}
	}
}

func leadingSystemMessages(messages []*schema.AgenticMessage) []*schema.AgenticMessage {
	i := 0
	for i < len(messages) && messages[i] != nil && messages[i].Role == schema.AgenticRoleTypeSystem {
		i++
	}
	return append([]*schema.AgenticMessage(nil), messages[:i]...)
}

func isCompactedMessage(msg *schema.AgenticMessage) bool {
	if msg == nil || msg.Extra == nil {
		return false
	}
	marked, _ := msg.Extra[extraCompactedKey].(bool)
	return marked
}

func storedUserMessages(msg *schema.AgenticMessage) []string {
	if msg == nil || msg.Extra == nil {
		return nil
	}
	switch v := msg.Extra[extraUserMessagesKey].(type) {
	case []string:
		return append([]string(nil), v...)
	case []any:
		out := make([]string, 0, len(v))
		for _, item := range v {
			if s, ok := item.(string); ok {
				out = append(out, s)
			}
		}
		return out
	default:
		return nil
	}
}

func collectUserTexts(messages []*schema.AgenticMessage) []string {
	var out []string
	for _, msg := range messages {
		if msg == nil {
			continue
		}
		if isCompactedMessage(msg) {
			out = append(out, storedUserMessages(msg)...)
			continue
		}
		if msg.Role != schema.AgenticRoleTypeUser {
			continue
		}
		var parts []string
		for _, block := range msg.ContentBlocks {
			if block != nil && block.UserInputText != nil && strings.TrimSpace(block.UserInputText.Text) != "" {
				parts = append(parts, strings.TrimSpace(block.UserInputText.Text))
			}
		}
		if len(parts) > 0 {
			out = append(out, strings.Join(parts, "\n"))
		}
	}
	return out
}

func formatUserTranscript(texts []string) string {
	var b strings.Builder
	for i, text := range texts {
		fmt.Fprintf(&b, "### User message %d\n\n%s\n\n", i+1, strings.TrimSpace(text))
	}
	return strings.TrimSpace(b.String())
}

func (c *Component) buildCompactedHistory(messages []*schema.AgenticMessage, p *pendingHandoff) ([]*schema.AgenticMessage, Report) {
	handoff := strings.TrimSpace(p.handoff)
	userTexts := collectUserTexts(messages)
	transcript := formatUserTranscript(userTexts)
	var b strings.Builder
	b.WriteString("The earlier conversation was compacted. Continue the task from the handoff document below. Do not ask the user to repeat information unless it is truly missing.\n\n")
	b.WriteString("## Handoff document\n\n")
	b.WriteString(handoff)
	if c.cfg.includeUserMessages && transcript != "" {
		b.WriteString("\n\n## User messages (verbatim, oldest first)\n\n")
		b.WriteString(transcript)
	}
	msg := schema.UserAgenticMessage(b.String())
	if msg.Extra == nil {
		msg.Extra = map[string]any{}
	}
	msg.Extra[extraCompactedKey] = true
	msg.Extra[extraUserMessagesKey] = append([]string(nil), userTexts...)
	report := Report{
		Trigger:          p.trigger,
		Handoff:          handoff,
		UserTranscript:   transcript,
		WindowTokens:     p.snapshot.Window,
		UsedTokens:       p.snapshot.Used,
		UsedPercent:      p.snapshot.UsedPercent,
		ReplacedMessages: len(messages),
	}
	return []*schema.AgenticMessage{msg}, report
}

var _ adk.TypedChatModelAgentMiddleware[*schema.AgenticMessage] = (*Component)(nil)
