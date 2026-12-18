# eino-ioc

[English](README.md) | [中文](README_zh.md)

[CloudWeGo Eino](https://github.com/cloudwego/eino) integration helpers for [go-kid/ioc](https://github.com/go-kid/ioc).

> **v0.2 direction**: eino-ioc is the pluginized assembly shell around Eino agents — **channel + runtime** plus replaceable plugin seams (sessions, compaction, observer, model middleware). See [docs/architecture.md](docs/architecture.md) for contracts and the roadmap.

New in this scaffold: `kernel` (Request/Event/Runtime/Channel seams) and `adkruntime` (Eino ADK adapter). The generic `effect`, `events` and `assembly` packages were promoted to go-kid/ioc and now live at `github.com/go-kid/ioc/ext/effect`, `.../ext/events` and `.../ext/assembly` (this module pins ioc `v1.6.5-0.20261218161138-bff29b77312b`).

`eino-ioc` does not replace either framework. It is a small set of glue for the places where their abstractions meet:

| Helper | What it does |
|---|---|
| `ChatModelComponent` | Binds the `eino.chat` config subtree to an OpenAI-compatible Eino chat model and exposes it as `model.BaseChatModel` |
| `QualifiedModel` | Gives a chat model an ioc qualifier / component name: fast vs. deep models without boilerplate |
| `ModelPostProcessor` | ioc `ComponentPostProcessor` that decorates every `model.BaseChatModel` (tracing, retry, budget, ...) |
| `CountingModel` | A tiny middleware example that counts Generate/Stream calls |
| `TokenBudget`, `BudgetModel` | A total-token budget guard, checked before each model call |
| `NewBudgetPostProcessor` | Convenience: one post-processor + one budget shared by all chat models |

Requires Go 1.21+. Developed and tested against `eino v0.9.24`, `eino-ext/components/model/openai v0.1.13` and `go-kid/ioc v1.6.5-0.20261218161138-bff29b77312b`.

## Install

```bash
go get github.com/go-kid/eino-ioc
```

## Quick start: config -> chat model

```yaml
# config.yaml
eino:
  chat:
    base_url: https://api.minimaxi.com/v1   # OpenAI-compatible endpoint, including /v1
    api_key: your-api-key
    model: MiniMax-M4
    max_completion_tokens: 4096              # includes reasoning tokens on M4
    reasoning_effort: high
    timeout_seconds: 120
```

```go
package main

import (
	"context"
	"fmt"
	"os"

	"github.com/cloudwego/eino/components/model"
	"github.com/cloudwego/eino/schema"
	"github.com/go-kid/ioc"
	"github.com/go-kid/ioc/app"
	"github.com/go-kid/ioc/configure/loader"

	"github.com/go-kid/eino-ioc"
)

type App struct {
	Model model.BaseChatModel `wire:""`
}

func main() {
	cfg, _ := os.ReadFile("config.yaml")

	root := &App{}
	a, err := ioc.Run(
		app.SetComponents(root, &einoioc.ChatModelComponent{}),
		app.SetConfigLoader(loader.NewRawLoader(cfg)),
	)
	if err != nil {
		panic(err)
	}
	defer a.Close()

	msg, err := root.Model.Generate(context.Background(),
		[]*schema.Message{schema.UserMessage("Hello!")})
	fmt.Println(msg.Content, err)
}
```

`ChatModelComponent` embeds `model.BaseChatModel` and builds the real `*openai.ChatModel` in `AfterPropertiesSet(ctx)`. ioc has no constructor injection, so the lifecycle callback is the natural place to call `einoopenai.NewChatModel`.

To use a different config prefix, declare your own tiny component:

```go
type MyModel struct {
	model.BaseChatModel
	Cfg *einoioc.ChatConfig `prefix:"my.chat"`
}
func (m *MyModel) AfterPropertiesSet(ctx context.Context) error {
	cm, err := m.Cfg.NewChatModel(ctx)
	m.BaseChatModel = cm
	return err
}
```

## Several models: qualifiers

```go
fast := einoioc.NewQualifiedModel(fastModel, "fast")
deep := einoioc.NewQualifiedModel(deepModel, "deep")

type Router struct {
	Fast model.BaseChatModel   `wire:",qualifier=fast"`
	Deep model.BaseChatModel   `wire:",qualifier=deep"`
	All  []model.BaseChatModel `wire:""`
}

a, _ := ioc.Run(app.SetComponents(&Router{}, fast, deep))
```

`QualifiedModel` implements ioc's `Qualifier()` and `Naming()` interfaces. ioc rejects two components with the same component name, so every qualifier must be unique. Set `ComponentName` on the wrapper if you need a name different from the qualifier.

## AOP: decorate every chat model

```go
pp := einoioc.NewModelPostProcessor(func(next model.BaseChatModel) model.BaseChatModel {
	return einoioc.NewCountingModel(next)
})
a, _ := ioc.Run(app.SetComponents(&root, &einoioc.ChatModelComponent{}, pp), ...)
```

`ModelPostProcessor` is a regular ioc `ComponentPostProcessor`: after a `model.BaseChatModel` component is initialized, its `Middleware` may return a decorated replacement. Consumers then receive the wrapper. The same hook can add tracing, caching, retry or the token budget below to every model in the application.

## Token budget

```go
budget := einoioc.NewTokenBudget(50_000)
guarded := einoioc.NewBudgetModel(root.Model, budget)

_, err := guarded.Generate(ctx, messages)
if errors.Is(err, einoioc.ErrBudgetExceeded) {
	// budget is used up
}
fmt.Println(budget.Used(), budget.Remaining())
```

Or let the post-processor share a single budget across all chat models:

```go
pp, budget := einoioc.NewBudgetPostProcessor(50_000)
a, _ := ioc.Run(app.SetComponents(&root, &einoioc.ChatModelComponent{}, pp), ...)
```

`TokenBudget` counts provider-reported `ResponseMeta.Usage.TotalTokens` (reasoning tokens included). The cap is checked **before** each call, so the last successful call may cross the limit slightly. For `Stream`, usage chunks are accounted as they arrive through `schema.StreamReaderWithConvert`. If a provider does not report usage, the budget sees 0 tokens for that call.

## Pattern: tools + Eino ADK agent

ioc's interface-slice injection works directly with Eino tools:

```go
type Assistant struct {
	Model model.BaseChatModel `wire:""`
	Tools []tool.BaseTool      `wire:""`

	Agent adk.Agent
}

addTool, _ := utils.InferTool("add", "add two integers", add)

func (a *Assistant) AfterPropertiesSet(ctx context.Context) error {
	ag, err := adk.NewChatModelAgent(ctx, &adk.ChatModelAgentConfig{
		Name:  "assistant",
		Model: a.Model,
		ToolsConfig: adk.ToolsConfig{
			ToolsNodeConfig: compose.ToolsNodeConfig{Tools: a.Tools},
		},
	})
	a.Agent = ag
	return err
}

ioc.Run(app.SetComponents(&Assistant{}, &einoioc.ChatModelComponent{}, addTool), ...)
```

Every registered `tool.BaseTool` appears in `Assistant.Tools` automatically. Combine this with ioc `ConditionalComponent` to enable tools by configuration. A complete compilable example is in `examples/agent`.

## Limits and notes

- v0.1 wraps the OpenAI-compatible adapter only (`eino-ext/components/model/openai`). Other Eino model adapters can be wired the same way with a small component.
- `ChatModelComponent` uses the fixed config prefix `eino.chat`.
- Reasoning effort values are passed through to the adapter; its exported constants only cover `low` / `medium` / `high`. Provider-specific values such as MiniMax's `max` use a type conversion and were not tested here.
- The budget is a soft cap between calls; it is not a request timeout.
- The middleware runs after initialization only; wrap models that are safe to substitute. Do not use it to change the `model.BaseChatModel` interface.

## Development

```bash
go test ./... -count=1
go vet ./...
```

All tests use `httptest` and a local stub model; no network or API keys are required.

## License

Apache License 2.0, see [LICENSE](LICENSE).
