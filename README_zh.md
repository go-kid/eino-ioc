# eino-ioc

[English](README.md) | 中文

[CloudWeGo Eino](https://github.com/cloudwego/eino) 与 [go-kid/ioc](https://github.com/go-kid/ioc) 的集成小工具。

| 组件 | 作用 |
|---|---|
| `ChatModelComponent` | 把 `eino.chat` 配置子树绑定成 OpenAI 兼容的 Eino ChatModel，以 `model.BaseChatModel` 注入 |
| `QualifiedModel` | 给模型加 ioc qualifier / 唯一组件名，做 fast / deep 多模型路由 |
| `ModelPostProcessor` | ioc `ComponentPostProcessor`：给所有 `model.BaseChatModel` 统一加中间层（tracing、重试、预算） |
| `CountingModel` | 一个最小的计数中间层示例 |
| `TokenBudget` / `BudgetModel` | 总 token 预算护栏，每次调用前检查 |
| `NewBudgetPostProcessor` | 一次生成 post-processor + 所有模型共享的预算 |

需要 Go 1.21+；实测于 `eino v0.9.24`、`eino-ext/components/model/openai v0.1.13`、`go-kid/ioc v1.6.5-0.20261218161138-bff29b77312b`。

> **v0.2 方向**：eino-ioc 是 Eino agent 外围的插件化装配壳 —— **channel + runtime**，加上可替换的插件缝（session、压缩、observer、模型中间层）。契约与路线图见 [docs/architecture.md](docs/architecture.md)。

本版新增：`kernel`（Request/Event/Runtime/Channel 契约）、`adkruntime`（Eino ADK 适配器）。通用的 `effect`、`events`、`assembly` 已反哺到 go-kid/ioc，现在位于 `github.com/go-kid/ioc/ext/effect`、`.../ext/events`、`.../ext/assembly`（本模块锁定 ioc `v1.6.5-0.20261218161138-bff29b77312b`）。

## 安装

```bash
go get github.com/go-kid/eino-ioc
```

## 快速开始

```yaml
eino:
  chat:
    base_url: https://api.minimaxi.com/v1
    api_key: your-api-key
    model: MiniMax-M4
    max_completion_tokens: 4096     # M4 的思考 token 也计入这里
    reasoning_effort: high
    timeout_seconds: 120
```

```go
type App struct {
	Model model.BaseChatModel `wire:""`
}

root := &App{}
a, err := ioc.Run(
	app.SetComponents(root, &einoioc.ChatModelComponent{}),
	app.SetConfigLoader(loader.NewRawLoader(cfg)),
)
defer a.Close()

msg, err := root.Model.Generate(ctx, []*schema.Message{schema.UserMessage("你好")})
```

ioc 没有构造函数注入：`ChatModelComponent` 在 `AfterPropertiesSet(ctx)` 里调用 `einoopenai.NewChatModel`，再把自己作为 `model.BaseChatModel` 提供出去。

## 多模型 qualifier

```go
fast := einoioc.NewQualifiedModel(fastModel, "fast")
deep := einoioc.NewQualifiedModel(deepModel, "deep")

type Router struct {
	Fast model.BaseChatModel   `wire:",qualifier=fast"`
	Deep model.BaseChatModel   `wire:",qualifier=deep"`
	All  []model.BaseChatModel `wire:""`
}
```

`QualifiedModel` 实现了 ioc 的 `Qualifier()` 与 `Naming()`。同类型多个模型必须有不同组件名，否则 ioc 会报重复注册；可用 `ComponentName` 单独指定名字。

## AOP 与预算

```go
pp := einoioc.NewModelPostProcessor(func(next model.BaseChatModel) model.BaseChatModel {
	return einoioc.NewCountingModel(next)
})

pp, budget := einoioc.NewBudgetPostProcessor(50_000)
```

`TokenBudget` 读 `ResponseMeta.Usage.TotalTokens`（含 reasoning）。在每次调用前检查，所以最后一次调用可能略微超限；`Stream` 的 usage 由 `StreamReaderWithConvert` 在 chunk 到达时累计。

## Eino 工具 + ADK Agent

```go
type Assistant struct {
	Model model.BaseChatModel `wire:""`
	Tools []tool.BaseTool      `wire:""`
	Agent adk.Agent
}
```

所有注册的 `tool.BaseTool` 会自动出现在 `Assistant.Tools` 里，`AfterPropertiesSet` 中传给 `adk.NewChatModelAgent`。完整可编译示例见 `examples/agent`。

## 限制

- v0.1 只封装了 OpenAI 兼容适配器（`eino-ext/components/model/openai`）。
- `ChatModelComponent` 固定使用前缀 `eino.chat`；自定义前缀请照 README 自己写一个十行的小组件。
- reasoning effort 原样传给适配器；其常量只有 low/medium/high，MiniMax 的 max 等值属于类型转换、未实测。
- 预算是调用间的软上限，不是请求超时。

## 开发与许可

```bash
go test ./... -count=1
go vet ./...
```

测试全部用 `httptest` 和本地 stub，不需要网络或 API key。Apache License 2.0。
