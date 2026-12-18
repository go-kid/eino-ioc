package einoioc

import (
	"github.com/cloudwego/eino/components/model"
	"github.com/go-kid/ioc/container"
)

// ModelMiddleware decorates an Eino chat model. Returning nil leaves the model
// untouched. Typical uses are tracing, caching, retry and token budgeting.
type ModelMiddleware func(next model.BaseChatModel) model.BaseChatModel

// ModelPostProcessor is an ioc ComponentPostProcessor that applies Middleware
// to every model.BaseChatModel component after initialization. Register it as a
// normal ioc component. All consumers then see the decorated model.
type ModelPostProcessor struct {
	Middleware ModelMiddleware
}

func NewModelPostProcessor(mw ModelMiddleware) *ModelPostProcessor {
	return &ModelPostProcessor{Middleware: mw}
}

func (p *ModelPostProcessor) PostProcessBeforeInitialization(component any, componentName string) (any, error) {
	return component, nil
}

func (p *ModelPostProcessor) PostProcessAfterInitialization(component any, componentName string) (any, error) {
	if p == nil || p.Middleware == nil {
		return component, nil
	}
	m, ok := component.(model.BaseChatModel)
	if !ok {
		return component, nil
	}
	if wrapped := p.Middleware(m); wrapped != nil {
		return wrapped, nil
	}
	return component, nil
}

var _ container.ComponentPostProcessor = (*ModelPostProcessor)(nil)
