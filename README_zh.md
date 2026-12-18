# eino-ioc

[English](README.md) | 中文

[CloudWeGo Eino](https://github.com/cloudwego/eino) 与 [go-kid/ioc](https://github.com/go-kid/ioc) 的集成小工具。

> **v0.2 方向**：eino-ioc 是 Eino agent 外围的插件化装配壳 —— **channel + runtime + loop 插件**，加上可替换的插件缝（session、压缩、observer、模型中间层）。契约与路线图见 [docs/architecture.md](docs/architecture.md)。

本版统一使用 Eino agentic 路径：`model.AgenticModel` / `*schema.AgenticMessage`（eino-ext `agenticopenai`）。旧的 `model.BaseChatModel` / `*schema.Message` 适配器已不再支持。

| 组件 | 作用 |
|---|---|
| `ChatModelComponent` | 把 `eino.chat` 配置子树绑定成 OpenAI 兼容的 Eino **AgenticModel**（`agenticopenai.ChatModel`），以 `model.AgenticModel` 注入 |
| `QualifiedModel` | 给模型加 ioc qualifier / 唯一组件名，做 fast / deep 多模型路由 |
| `ModelPostProcessor` | ioc `ComponentPostProcessor`：给所有 `model.AgenticModel` 统一加中间层（tracing、重试、预算） |
| `CountingModel` | 一个最小的计数中间层示例 |
| `TokenBudget` / `BudgetModel` | 总 token 预算护栏，每次调用前检查 |
| `NewBudgetPostProcessor` | 一次生成 post-processor + 所有模型共享的预算 |
| `loop/adkchat.Loop` | 内置 `kernel.Loop` 插件：用注入的 AgenticModel、工具和 `eino.loop` 配置构建 ADK `TypedChatModelAgent`（无工具是 chat，有工具是 ReAct） |
| `adkruntime` | 底层适配器：typed ADK `Runner`（`*schema.AgenticMessage`）→ `kernel.Runtime` |
| `kernel` | 契约：`Request`、`Event`、`Runtime`、`Loop`、`Channel`、`RuntimePlugin`、`SessionStore`、`Compactor`、`Observer` |

需要 Go 1.22+（agenticopenai 要求 Go 1.22）；实测于 `eino v0.9.24`、`eino-ext/components/model/agenticopenai v0.2.5`、`go-kid/ioc v1.6.5-0.20261218161138-bff29b77312b`。

## 安装

```bash
go get github.com/go-kid/eino-ioc
```

## 快速开始：配置 → AgenticModel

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
	Model model.AgenticModel `wire:""`
}

root := &App{}
a, err := ioc.Run(
	app.SetComponents(root, &einoioc.ChatModelComponent{}),
	app.SetConfigLoader(loader.NewRawLoader(cfg)),
)
defer a.Close()

msg, err := root.Model.Generate(ctx, []*schema.AgenticMessage{schema.UserAgenticMessage("你好")})
```

ioc 没有构造函数注入：`ChatModelComponent` 在 `AfterPropertiesSet(ctx)` 里调用 `agenticopenai.NewChatModel`，再把自己作为 `model.AgenticModel` 提供出去。文本在 `AgenticMessage.ContentBlocks`（`AssistantGenText`）中，工具调用/结果也是内容块。

## 多模型 qualifier

```go
fast := einoioc.NewQualifiedModel(fastModel, "fast")
deep := einoioc.NewQualifiedModel(deepModel, "deep")

type Router struct {
	Fast model.AgenticModel   `wire:",qualifier=fast"`
	Deep model.AgenticModel   `wire:",qualifier=deep"`
	All  []model.AgenticModel `wire:""`
}
```

`QualifiedModel` 实现了 ioc 的 `Qualifier()` 与 `Naming()`。同类型多个模型必须有不同组件名，否则 ioc 会报重复注册；可用 `ComponentName` 单独指定名字。

## AOP 与预算

```go
pp := einoioc.NewModelPostProcessor(func(next model.AgenticModel) model.AgenticModel {
	return einoioc.NewCountingModel(next)
})

pp, budget := einoioc.NewBudgetPostProcessor(50_000)
```

`TokenBudget` 读 `ResponseMeta.TokenUsage.TotalTokens`（含 reasoning）。在每次调用前检查，所以最后一次调用可能略微超限；`Stream` 的 usage 由 `StreamReaderWithConvert` 在 chunk 到达时累计。

## Loop 插件：chat / ReAct（`kernel.Loop`）

loop 是构建期插件：它持有或接收自己的依赖，构建 ADK agent，并返回 `kernel.Runtime`。内置的 `loop/adkchat.Loop` 实现 `kernel.Loop`：无工具时是 chat loop，有工具时 ADK `ChatModelAgent` 自动跑 ReAct。以后 DeepAgent 等 loop 就是新的 `kernel.Loop` 实现。

```yaml
eino:
  loop:
    agent_name: eino-ioc-example
    description: An Eino agent wired by go-kid/ioc
    instruction: You are a concise assistant. Use the add tool for arithmetic.
    max_iterations: 20
    enable_streaming: true
```

```go
type Assistant struct {
	Loop    kernel.Loop `wire:""`
	Runtime kernel.Runtime
}

func (a *Assistant) AfterPropertiesSet(ctx context.Context) error {
	rt, err := a.Loop.Build(ctx)
	if err != nil {
		return err
	}
	a.Runtime = rt
	return nil
}

addTool, _ := utils.InferTool("add", "add two integers", add)
root := &Assistant{}
ioc.Run(app.SetComponents(root, &einoioc.ChatModelComponent{}, &adkchat.Loop{}, addTool), ...)
```

`adkchat.Loop` 注入 `Model model.AgenticModel`、所有注册的 `[]tool.BaseTool`（可选切片）以及可选的 `eino.loop` 配置（缺失时使用默认值）；它实现了 `Qualifier()`，多个 loop 插件时可用 `wire:",qualifier=adk-chat"` 标签选择；注册的工具会自动传给 ADK agent。运行时用 `kernel.Request{Messages: []*schema.AgenticMessage{...}}`；完整可编译示例见 `examples/agent`。

`kernel.RuntimePlugin` 是每次运行装饰 Runtime 的 seam（`Wrap(next Runtime) Runtime`）；`kernel.Loop` 选择并构建 loop，两者是分开的插件点。

## 限制

- 只支持 agentic 路径：`model.AgenticModel`、`*schema.AgenticMessage`、`adk.TypedRunner[*schema.AgenticMessage]`；旧 `model.BaseChatModel` / `*schema.Message` 兼容已移除。
- `ChatModelComponent` 使用 `agenticopenai.NewChatModel`（Chat Completions）适配器，固定前缀 `eino.chat`；尚未接入 `agenticopenai.NewResponsesModel`。
- `adkchat.Loop` 固定前缀 `eino.loop`，插件名 `adk-chat`；新 loop 就是新的 `kernel.Loop` 实现。
- `reasoning_effort` 经 `ExtraFields` 作为顶层字段透传；provider 特有值不做校验。
- agentic 消息的角色在 `TypedMessageVariant.AgenticRole`；工具调用/结果是 content blocks，所以 `kernel.Event` 不再单独带 `ToolName`。
- 预算是调用间的软上限，不是请求超时。
- 中间层只做初始化后的包装；不要用它改变 `model.AgenticModel` 接口。

## 开发与许可

```bash
go test ./... -count=1
go vet ./...
```

测试全部用 `httptest` 和本地 stub，不需要网络或 API key。Apache License 2.0。
