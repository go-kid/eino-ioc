package einoioc_test

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/cloudwego/eino/components/model"
	"github.com/cloudwego/eino/schema"
)

// stubModel is a tiny model.AgenticModel used by the tests.
type stubModel struct {
	reply       string
	totalTokens int
}

func agenticAssistant(text string, totalTokens int) *schema.AgenticMessage {
	return &schema.AgenticMessage{
		Role:          schema.AgenticRoleTypeAssistant,
		ContentBlocks: []*schema.ContentBlock{schema.NewContentBlock(&schema.AssistantGenText{Text: text})},
		ResponseMeta:  &schema.AgenticResponseMeta{TokenUsage: &schema.TokenUsage{TotalTokens: totalTokens}},
	}
}

func agenticText(msg *schema.AgenticMessage) string {
	if msg == nil {
		return ""
	}
	var b strings.Builder
	for _, block := range msg.ContentBlocks {
		if block.AssistantGenText != nil {
			b.WriteString(block.AssistantGenText.Text)
		}
	}
	return b.String()
}

func (s *stubModel) Generate(_ context.Context, _ []*schema.AgenticMessage, _ ...model.Option) (*schema.AgenticMessage, error) {
	return agenticAssistant(s.reply, s.totalTokens), nil
}

func (s *stubModel) Stream(_ context.Context, _ []*schema.AgenticMessage, _ ...model.Option) (*schema.StreamReader[*schema.AgenticMessage], error) {
	chunks := []*schema.AgenticMessage{agenticAssistant(s.reply, 0)}
	if s.totalTokens > 0 {
		chunks = append(chunks, &schema.AgenticMessage{
			Role:         schema.AgenticRoleTypeAssistant,
			ResponseMeta: &schema.AgenticResponseMeta{TokenUsage: &schema.TokenUsage{TotalTokens: s.totalTokens}},
		})
	}
	return schema.StreamReaderFromArray(chunks), nil
}

func chatStub(t *testing.T, got *map[string]any) *httptest.Server {
	t.Helper()
	return httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/v1/chat/completions" {
			http.NotFound(w, r)
			return
		}
		if got != nil {
			_ = json.NewDecoder(r.Body).Decode(got)
		}
		w.Header().Set("Content-Type", "application/json")
		fmt.Fprint(w, "{\"id\":\"cmpl-1\",\"object\":\"chat.completion\",\"created\":1,\"model\":\"MiniMax-M4\",\"choices\":[{\"index\":0,\"message\":{\"role\":\"assistant\",\"content\":\"stub answer\"},\"finish_reason\":\"stop\"}],\"usage\":{\"prompt_tokens\":5,\"completion_tokens\":2,\"total_tokens\":7}}")
	}))
}

func chatConfigYAML(baseURL string) []byte {
	return []byte(fmt.Sprintf("eino:\n  chat:\n    base_url: %s/v1\n    api_key: test-key\n    model: MiniMax-M4\n    max_completion_tokens: 64\n    reasoning_effort: low\n    timeout_seconds: 5\n", baseURL))
}
