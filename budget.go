package einoioc

import (
	"context"
	"errors"
	"fmt"
	"sync/atomic"

	"github.com/cloudwego/eino/components/model"
	"github.com/cloudwego/eino/schema"
)

// ErrBudgetExceeded is returned by BudgetModel once a TokenBudget has been used
// up. The check happens before a call; the last successful call may go over the
// limit.
var ErrBudgetExceeded = errors.New("einoioc: token budget exceeded")

// TokenBudget is a concurrency-safe total-token budget. "Total tokens" means
// the provider-reported ResponseMeta.Usage.TotalTokens (reasoning included).
type TokenBudget struct {
	limit int64
	used  atomic.Int64
}

func NewTokenBudget(limit int64) *TokenBudget {
	if limit < 0 {
		limit = 0
	}
	return &TokenBudget{limit: limit}
}

func (b *TokenBudget) Limit() int64 { return b.limit }
func (b *TokenBudget) Used() int64  { return b.used.Load() }
func (b *TokenBudget) Remaining() int64 {
	r := b.limit - b.used.Load()
	if r < 0 {
		return 0
	}
	return r
}

// Exceeded reports whether the budget is used up.
func (b *TokenBudget) Exceeded() bool { return b.used.Load() >= b.limit }

func (b *TokenBudget) Reset() { b.used.Store(0) }
func (b *TokenBudget) add(n int64) {
	if n > 0 {
		b.used.Add(n)
	}
}

// BudgetModel wraps an Eino chat model with a TokenBudget check. It counts usage
// reported by Generate and by the chunks of Stream (Eino puts usage in the last
// chunk of an OpenAI-compatible stream).
type BudgetModel struct {
	model.BaseChatModel
	Budget *TokenBudget
}

func NewBudgetModel(next model.BaseChatModel, budget *TokenBudget) *BudgetModel {
	return &BudgetModel{BaseChatModel: next, Budget: budget}
}

func (m *BudgetModel) Unwrap() model.BaseChatModel { return m.BaseChatModel }

func (m *BudgetModel) check() error {
	if m.Budget == nil {
		return errors.New("einoioc: BudgetModel has a nil TokenBudget")
	}
	if m.Budget.Exceeded() {
		return fmt.Errorf("%w: used %d of %d tokens", ErrBudgetExceeded, m.Budget.Used(), m.Budget.Limit())
	}
	return nil
}

func usageTokens(msg *schema.Message) int64 {
	if msg == nil || msg.ResponseMeta == nil || msg.ResponseMeta.Usage == nil {
		return 0
	}
	u := msg.ResponseMeta.Usage
	if u.TotalTokens > 0 {
		return int64(u.TotalTokens)
	}
	if u.PromptTokens+u.CompletionTokens > 0 {
		return int64(u.PromptTokens + u.CompletionTokens)
	}
	return 0
}

func (m *BudgetModel) Generate(ctx context.Context, in []*schema.Message, opts ...model.Option) (*schema.Message, error) {
	if err := m.check(); err != nil {
		return nil, err
	}
	msg, err := m.BaseChatModel.Generate(ctx, in, opts...)
	if err == nil {
		m.Budget.add(usageTokens(msg))
	}
	return msg, err
}

func (m *BudgetModel) Stream(ctx context.Context, in []*schema.Message, opts ...model.Option) (*schema.StreamReader[*schema.Message], error) {
	if err := m.check(); err != nil {
		return nil, err
	}
	sr, err := m.BaseChatModel.Stream(ctx, in, opts...)
	if err != nil {
		return nil, err
	}
	var seen int64
	return schema.StreamReaderWithConvert(sr, func(chunk *schema.Message) (*schema.Message, error) {
		if t := usageTokens(chunk); t > seen {
			m.Budget.add(t - seen)
			seen = t
		}
		return chunk, nil
	}), nil
}

// NewBudgetPostProcessor builds a ModelPostProcessor that wraps every chat
// model in a BudgetModel sharing one budget. Read the returned TokenBudget to
// observe usage.
func NewBudgetPostProcessor(limit int64) (*ModelPostProcessor, *TokenBudget) {
	budget := NewTokenBudget(limit)
	return NewModelPostProcessor(func(next model.BaseChatModel) model.BaseChatModel {
		return NewBudgetModel(next, budget)
	}), budget
}

var _ model.BaseChatModel = (*BudgetModel)(nil)
