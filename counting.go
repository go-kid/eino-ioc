package einoioc

import (
	"context"
	"sync/atomic"

	"github.com/cloudwego/eino/components/model"
	"github.com/cloudwego/eino/schema"
)

// CountingModel counts Generate/Stream calls on an Eino AgenticModel. It is a
// small example of the ModelMiddleware pattern.
type CountingModel struct {
	model.AgenticModel
	calls atomic.Int64
}

func NewCountingModel(next model.AgenticModel) *CountingModel {
	return &CountingModel{AgenticModel: next}
}

func (m *CountingModel) Calls() int64               { return m.calls.Load() }
func (m *CountingModel) Reset()                     { m.calls.Store(0) }
func (m *CountingModel) Unwrap() model.AgenticModel { return m.AgenticModel }

func (m *CountingModel) Generate(ctx context.Context, in []*schema.AgenticMessage, opts ...model.Option) (*schema.AgenticMessage, error) {
	m.calls.Add(1)
	return m.AgenticModel.Generate(ctx, in, opts...)
}

func (m *CountingModel) Stream(ctx context.Context, in []*schema.AgenticMessage, opts ...model.Option) (*schema.StreamReader[*schema.AgenticMessage], error) {
	m.calls.Add(1)
	return m.AgenticModel.Stream(ctx, in, opts...)
}

var _ model.AgenticModel = (*CountingModel)(nil)
