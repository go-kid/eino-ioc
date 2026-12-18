// Package einoioc connects the CloudWeGo Eino LLM framework with go-kid/ioc.
//
// It provides:
//   - ChatModelComponent: binds an "eino.chat" config subtree to an
//     OpenAI-compatible Eino chat model. Other components inject it through
//     the model.BaseChatModel interface with the ioc wire tag.
//   - QualifiedModel: wraps a chat model so ioc's qualifier-based selection
//     (wire:",qualifier=fast") can choose between several models.
//   - ModelPostProcessor: an ioc ComponentPostProcessor that decorates every
//     model.BaseChatModel after initialization (token budgets, tracing, retry).
//   - TokenBudget and BudgetModel: a small total-token budget guard.
//
// ioc components are already-constructed values. Constructors that need a
// context (for example einoopenai.NewChatModel) are called from the ioc
// lifecycle callback AfterPropertiesSet(ctx).
package einoioc
