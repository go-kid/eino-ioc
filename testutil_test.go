package einoioc_test

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/cloudwego/eino/components/model"
	"github.com/cloudwego/eino/schema"
)

// stubModel is a tiny model.BaseChatModel used by the tests.
type stubModel struct {
	reply       string
	totalTokens int
}

func (s *stubModel) Generate(_ context.Context, _ []*schema.Message, _ ...model.Option) (*schema.Message, error) {
	return &schema.Message{
		Role: schema.Assistant, Content: s.reply,
		ResponseMeta: &schema.ResponseMeta{FinishReason: "stop", Usage: &schema.TokenUsage{TotalTokens: s.totalTokens}},
	}, nil
}

func (s *stubModel) Stream(_ context.Context, _ []*schema.Message, _ ...model.Option) (*schema.StreamReader[*schema.Message], error) {
	chunks := []*schema.Message{{Role: schema.Assistant, Content: s.reply}}
	if s.totalTokens > 0 {
		chunks = append(chunks, &schema.Message{ResponseMeta: &schema.ResponseMeta{
			FinishReason: "stop", Usage: &schema.TokenUsage{TotalTokens: s.totalTokens},
		}})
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
