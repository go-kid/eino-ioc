package einoioc

import (
	"context"
	"sync/atomic"

	"github.com/cloudwego/eino/components/model"
	"github.com/cloudwego/eino/schema"
)

// CountingModel counts Generate/Stream calls on an Eino chat model. It is a
// small example of the ModelMiddleware pattern.
type CountingModel struct {
	model.BaseChatModel
	calls atomic.Int64
}

func NewCountingModel(next model.BaseChatModel) *CountingModel {
	return &CountingModel{BaseChatModel: next}
}

func (m *CountingModel) Calls() int64                { return m.calls.Load() }
func (m *CountingModel) Reset()                      { m.calls.Store(0) }
func (m *CountingModel) Unwrap() model.BaseChatModel { return m.BaseChatModel }

func (m *CountingModel) Generate(ctx context.Context, in []*schema.Message, opts ...model.Option) (*schema.Message, error) {
	m.calls.Add(1)
	return m.BaseChatModel.Generate(ctx, in, opts...)
}

func (m *CountingModel) Stream(ctx context.Context, in []*schema.Message, opts ...model.Option) (*schema.StreamReader[*schema.Message], error) {
	m.calls.Add(1)
	return m.BaseChatModel.Stream(ctx, in, opts...)
}

var _ model.BaseChatModel = (*CountingModel)(nil)
