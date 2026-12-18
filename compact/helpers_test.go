package compact

import (
	"strings"
	"testing"

	"github.com/cloudwego/eino/schema"
	"github.com/go-kid/eino-ioc/contextmeter"
)

func TestCollectUserTextsAcrossCompactions(t *testing.T) {
	old := schema.UserAgenticMessage("compacted blob should not be treated as a new user message")
	old.Extra = map[string]any{
		extraCompactedKey:    true,
		extraUserMessagesKey: []any{"first user message", "second user message"},
	}
	toolResult := &schema.AgenticMessage{
		Role: schema.AgenticRoleTypeUser,
		ContentBlocks: []*schema.ContentBlock{schema.NewContentBlock(&schema.FunctionToolResult{
			CallID: "c1", Name: "add",
			Content: []*schema.FunctionToolResultContentBlock{{Text: &schema.UserInputText{Text: "tool output"}}},
		})},
	}
	msgs := []*schema.AgenticMessage{
		schema.SystemAgenticMessage("system text"),
		old,
		assistantTextForTest("answer"),
		toolResult,
		schema.UserAgenticMessage("third user message"),
	}
	got := collectUserTexts(msgs)
	want := []string{"first user message", "second user message", "third user message"}
	if strings.Join(got, "|") != strings.Join(want, "|") {
		t.Fatalf("collected = %q, want %q", got, want)
	}
	if sys := leadingSystemMessages(msgs); len(sys) != 1 || sys[0].Role != schema.AgenticRoleTypeSystem {
		t.Fatalf("system prefix = %+v", sys)
	}
}

func assistantTextForTest(text string) *schema.AgenticMessage {
	return &schema.AgenticMessage{
		Role:          schema.AgenticRoleTypeAssistant,
		ContentBlocks: []*schema.ContentBlock{schema.NewContentBlock(&schema.AssistantGenText{Text: text})},
	}
}

func TestBuildCompactedHistoryIncludesTranscriptAndExtra(t *testing.T) {
	msgs := []*schema.AgenticMessage{
		schema.SystemAgenticMessage("system"),
		schema.UserAgenticMessage("user one"),
		assistantTextForTest("answer one"),
		schema.UserAgenticMessage("user two"),
	}
	comp := &Component{cfg: resolvedConfig{includeUserMessages: true}}
	conv, report := comp.buildCompactedHistory(msgs, &pendingHandoff{
		handoff:  "HANDOFF",
		trigger:  TriggerThreshold,
		snapshot: contextmeter.Snapshot{Window: 1000, Used: 900, UsedPercent: 90},
	})
	if len(conv) != 1 || conv[0].Role != schema.AgenticRoleTypeUser {
		t.Fatalf("compacted conv = %+v", conv)
	}
	text := ""
	for _, block := range conv[0].ContentBlocks {
		if block.UserInputText != nil {
			text += block.UserInputText.Text
		}
	}
	for _, want := range []string{"HANDOFF", "user one", "user two", "User messages (verbatim"} {
		if !strings.Contains(text, want) {
			t.Fatalf("compacted text missing %q: %q", want, text)
		}
	}
	if conv[0].Extra[extraCompactedKey] != true {
		t.Fatalf("compacted marker missing: %+v", conv[0].Extra)
	}
	stored, ok := conv[0].Extra[extraUserMessagesKey].([]string)
	if !ok || len(stored) != 2 || stored[0] != "user one" || stored[1] != "user two" {
		t.Fatalf("stored user messages = %#v", conv[0].Extra[extraUserMessagesKey])
	}
	if report.Handoff != "HANDOFF" || report.UsedTokens != 900 || report.WindowTokens != 1000 || report.ReplacedMessages != 4 {
		t.Fatalf("report = %+v", report)
	}

	comp.cfg.includeUserMessages = false
	conv, _ = comp.buildCompactedHistory(msgs, &pendingHandoff{handoff: "HANDOFF", trigger: TriggerTool})
	text = ""
	for _, block := range conv[0].ContentBlocks {
		if block.UserInputText != nil {
			text += block.UserInputText.Text
		}
	}
	if !strings.Contains(text, "HANDOFF") || strings.Contains(text, "User messages (verbatim") || strings.Contains(text, "user one") {
		t.Fatalf("transcript should be omitted when includeUserMessages=false: %q", text)
	}
}

func TestConfigValidation(t *testing.T) {
	if err := (&Component{Config: &Config{SoftThreshold: 0.9, HardThreshold: 0.7}}).AfterPropertiesSet(); err == nil {
		t.Fatal("expected error when soft >= hard")
	}
	if err := (&Component{Config: &Config{SoftThreshold: 70, HardThreshold: 90}}).AfterPropertiesSet(); err != nil {
		t.Fatalf("percentage thresholds should be accepted: %v", err)
	}
}
