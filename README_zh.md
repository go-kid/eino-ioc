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
| `skill` | 官方 Eino skill middleware 集成：`skill.DirBackend` 扫描 `<dir>/*/SKILL.md`，`skill.RemoteBackend` 通过 HTTP 调中央提示词仓库；`skill.Component` 是可注入的 typed middleware（backend 或 `eino.skill.dirs`），通过 `adkchat.Loop.Handlers` 接入 |
| `adkruntime` | 底层适配器：typed ADK `Runner`（`*schema.AgenticMessage`）→ `kernel.Runtime` |
| `kernel` | 契约：`Request`、`Event`、`Runtime`、`Loop`、`Channel`、`RuntimePlugin`、`SessionEventStore`、`Compactor`、`Observer` |
| `channel/cli` | 可复用终端 channel：交互式 REPL 与单轮 `RunOnce`；渲染 assistant/tool 事件；实现 `hitl.Responder`（编号问题 + `(recommended)` 标记，审批 `y/N` 一次性授权） |
| `agent` | 运行时 agent 装配层：纯数据 `Definition`；`Factory`（纯 Go，无 ioc/YAML）按 agent 构建独立 `kernel.Runtime`；`ToolRegistry` 工具白名单；原子 `Registry`（`ID@Version`）与 `Router`（实现 `kernel.Runtime`，按 `Request.AgentID` 路由，`agent/session` 会话隔离） |
| `agent/ioc` | 可选 ioc 适配器 `RuntimeHost`：绑定 `eino.agents.definitions` 与共享工具/store/HITL/observer 组件，调用 `agent.Registry`/`Factory`，暴露 Router；自身不包含构造逻辑 |
| `stream` | 类型化消费层：`Normalize(kernel.Event)` → `stream.Event`（`KindText` / `KindReasoning` / `KindToolCall` / `KindToolResult` / `KindDone`）；`Run` 累积 `stream.Result` |
| `callback` | 回调薄封装：`callback.Run(ctx, rt, req, callback.Handlers{OnStart, OnStreamingText, OnReasoning, OnToolCall, OnToolResult, OnDone})` |
| `observer` | `observer.Plugin` —— `kernel.RuntimePlugin`，每次 Run 调用 `kernel.Observer` 的 `OnRunStart` / `OnEvent` / `OnRunEnd` |
| `session` | Session 历史加载：`kernel.SessionEventStore` 事件日志、`session.JSONLStore` / `session.InMemoryStore`、`session.Plugin` runtime 插件、`ReplayMessages` / `LoadMessages` 辅助函数 |
| `contextmeter` | 共享上下文窗口计量：`eino.context.window`（默认 300000）、`Snapshot{Window, Used, Remaining, UsedPercent}`；代码可替换 `Estimator` |
| `prompt` | `prompt.Static` 把稳定 text/file 追加到提示词开头的 instruction；`prompt.Dynamic` 通过 `WrapModel` 把 Go 模板生成的 `<dynamic_context>` 消息追到模型输入尾部（永不落库） |
| `compact` | middleware + 始终可见的 `compact_context(handoff)` 工具：70% 软提示、90% 强制压缩、下一模型节点替换 state、`messages_replaced` 持久化、用户消息转录、`Auditor` 审计；内部 tool 事件标 `kernel.Event.Internal` |
| `hitl` | 阻塞式 HITL seam：`Questions` / `Approvals` 服务、`QuestionAnswerer` / `ApprovalAnswerer` / `Responder` 链、context 级 answerer、`Auditor`；封闭结果 `allowed-once` / `rejected` / `cancelled` / `unavailable`；审批 fail-closed |
| `askuser` | 模型提问工具 middleware：结构化问题 + options（显式 `recommended` 标记，推荐项排第一）、`multi_select`、自定义答案、跳过语义、阻塞等待；工具始终可见 |
| `approval` | 系统强制工具审批 middleware（`eino.approval`）：政策 `ask`/`never`、工具名单 + 原因；包装全部四种 Eino tool-call 形式；仅 `allowed-once` 执行工具；拒绝返回带 `APPROVAL_*` code 的模型可见 JSON tool result；审计 asked/decided 成对记录 |

需要 Go 1.22+（agenticopenai 要求 Go 1.22）；实测于 `eino v0.9.24`、`eino-ext/components/model/agenticopenai v0.2.5`、`go-kid/ioc v1.6.5-0.20261218161138-bff29b77312b`。

## 安装

```bash
go get github.com/go-kid/eino-ioc
```

## 三层消费模型

不管用哪一层，运行时输出的原始事件流都是同一份；按任务选层：

1. **原始事件流（核心）**：`kernel.Runtime.Run(ctx, req, emit)` 直接发出 `kernel.Event`。`EventMessage` 携带完整的 `*schema.AgenticMessage`（`ContentBlocks` 全保留），`EventDone` 带 usage。控制力最强，不做任何便利封装。
2. **类型化事件 + 聚合结果（`stream`）**：`stream.Run(ctx, rt, req, onEvent)` 把 `ContentBlocks` 归纳为小的 typed 事件，并累积 `stream.Result`。
   - `KindText` → `Event.Text`；`KindReasoning` → `Event.Reasoning`
   - `KindToolCall` → `Event.ToolCall`（`CallID`、`Name`、`Arguments`）
   - `KindToolResult` → `Event.ToolResult`（`CallID`、`Name`、`Text`、`Raw`）
   - `KindDone` → `Event.Usage`
   - 已有原始事件时可用 `stream.Normalize(kernel.Event) []stream.Event`；`Event.Raw` 始终保留原 kernel 事件；流式 chunk 的 `Event.StreamID` 非空并归组同一逻辑消息
   - `stream.Result` 包含 `Text`、`Reasoning`、`ToolCalls`、`ToolResults`、`Messages`、`Usage`
3. **回调外观（`callback`）**：`callback.Run(ctx, rt, req, callback.Handlers{...})` 把 typed 事件分发给可选的函数字段：`OnStart`、`OnStreamingText`、`OnReasoning`、`OnToolCall`、`OnToolResult`、`OnDone`。nil 字段跳过；回调返回错误会中止本次 Run。它返回同一个 `stream.Result`，可以边写文本边在最后检查聚合结果。

```go
var reply strings.Builder
res, err := callback.Run(ctx, rt, req, callback.Handlers{
	OnStreamingText: func(_ context.Context, delta string) error {
		_, err := reply.WriteString(delta)
		return err
	},
	OnReasoning: func(_ context.Context, delta string) error {
		return nil // 可选：把 reasoning 也发给客户端
	},
	OnToolCall: func(_ context.Context, call stream.ToolCall) error {
		fmt.Println("tool call:", call.Name, call.Arguments)
		return nil
	},
})
```

`observer.Plugin` 是固定点位 observer 接线：放进 runtime 插件链（`Plugins []kernel.RuntimePlugin`），它会在 `OnRunStart`、`OnEvent`、`OnRunEnd` 调用每个被注入的 `kernel.Observer`。Observer 只是日志/trace/metrics 的只读 tap，不改写请求，也不写传输响应。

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

`adkchat.Loop` 还接受可选的 `Handlers []adk.TypedChatModelAgentMiddleware[*schema.AgenticMessage]`；ioc 的 interface-slice 注入可以把官方 Eino middleware 组件（例如 `skill.Component`）接上，而不改 loop。`kernel.RuntimePlugin` 是每次运行装饰 Runtime 的 seam（`Wrap(next Runtime) Runtime`）；`kernel.Loop` 选择并构建 loop，两者是分开的插件点。

## Skill 能力（`skill`）

Eino 官方 `adk/middlewares/skill` 会注入 Skills System instruction 和一个 skill 工具，工具背后是 Eino 的 `skill.Backend` 接口（`List` / `Get`）。eino-ioc 把它包成 ioc 插件：

- `skill.DirBackend`：本地目录 backend。与 Eino filesystem skill backend 相同，只扫描每个配置目录的一级子目录并读取 `<dir>/<skill>/SKILL.md`；YAML frontmatter 解析 `name`、`description`、`context`、`agent`、`model`，正文成为 `Skill.Content`。多个目录会合并；重名、缺少 name、frontmatter 非法都会报错。它直接实现 Eino 的 `skill.Backend`，不依赖较重的 eino-ext local filesystem backend。
- `skill.Component`：内嵌 `adk.TypedChatModelAgentMiddleware[*schema.AgenticMessage]` 的 ioc 组件。初始化时用注入的 `skill.Backend`（优先）或 `eino.skill.dirs`（走 `DirBackend`）构建 `skill.NewTyped`。`AgentHub` / `ModelHub` 可选注入，用于 `fork` / `fork_with_context`；inline 模式不需要。
- `skill.RemoteBackend`：面向中央 skill / 提示词仓库的 HTTP 适配器。配置：`BaseURL`、`HTTPClient`、`Headers`（Bearer token 等）、`ListPath`（默认 `/skills`）与 `GetPath`（默认 `/skills/{name}`，`{name}` 会被 URL 转义）。`List` 接受 frontmatter 对象的 JSON 数组或 `{"skills":[...]}`；`Get` 读取扁平对象：frontmatter 字段 + `content` + 可选 `base_directory`。非 2xx 会报错。若仓库格式不同，直接实现 Eino 的 `skill.Backend`。
- `adkchat.Loop.Handlers []adk.TypedChatModelAgentMiddleware[*schema.AgenticMessage]`（可选 ioc slice）会传给 `TypedChatModelAgentConfig.Handlers`；注册 `&skill.Component{}` 即自动挂载。

```yaml
eino:
  skill:
    dirs: [./skills]           # 一级子目录，各自包含 SKILL.md
    skill_tool_name: skill     # 可选，Eino 默认 skill
```

```go
// 配置提供 dirs，或注入一个 skill.Backend 组件
ioc.Run(app.SetComponents(
	host, &einoioc.ChatModelComponent{}, &adkchat.Loop{}, &skill.Component{},
), ...)
```

通过 HTTP 中央仓库适配：

```go
remote, err := skill.NewRemoteBackend(&skill.RemoteBackendConfig{
	BaseURL: "https://prompts.example.com/api",
	Headers: http.Header{"Authorization": []string{"Bearer " + token}},
})
if err != nil {
	panic(err)
}
ioc.Run(app.SetComponents(host, &einoioc.ChatModelComponent{}, &adkchat.Loop{}, &skill.Component{Backend: remote}), ...)
```

其他自定义 backend 只需实现 Eino 的 `skill.Backend`（作为组件注入 `skill.Component.Backend`）：

```go
type MyBackend struct{}
func (MyBackend) List(ctx context.Context) ([]skill.FrontMatter, error) { ... }
func (MyBackend) Get(ctx context.Context, name string) (skill.Skill, error) { ... }
```

Skill 默认 inline 模式；`fork` / `fork_with_context` 需要注入 `AgentHub` 与 `ModelHub`。Skill 正文会带绝对 `BaseDirectory`；如果 agent 需要读取辅助文件或执行脚本，再把 Eino filesystem middleware 作为另一个 handler 加上。

## 提示词、上下文计量与压缩

`contextmeter.Meter` 是共享的普通 ioc 组件；`prompt.*` 与 `compact.Component` 是 typed middleware/handler 组件。注册后 ioc 会把 middleware 注入 `adkchat.Loop.Handlers`，并把共享 meter 注入使用方。

```yaml
eino:
  context:
    window: 300000              # 默认 300k
  prompt:
    static:
      text: |
        You are a concise assistant with stable project rules.
      # file: ./prompts/stable.md  # 可选，追加在 text 之后
    dynamic:
      role: user                # 或 system；默认 user
      text: |
        Current time: {{ .Now.Format "2006-01-02 15:04:05 MST" }}
        Context window: {{ .Used }}/{{ .Window }} tokens ({{ printf "%.1f" .UsedPercent }}%), {{ .Remaining }} remaining
  compact:
    soft_threshold: 70          # 支持比例 0.70 或百分数 70；默认 0.70
    hard_threshold: 90          # 默认 0.90
    include_user_messages: true # true = 交接文档 + 原样用户消息；false = 纯交接文档
    tool_name: compact_context
  loop:
    internal_tools: [compact_context] # 默认；stream/callback 隐藏
```

- `contextmeter.Meter`：阈值与动态提示共用同一个窗口。`Snapshot` 含 `Window`、`Used`、`Remaining`、`UsedPercent`；默认估算器是 JSON 字节/4 的粗略启发式（中文会偏高估；需要精确 tokenizer 可在代码中替换 `Estimator`）。注册 `&contextmeter.Meter{}` 才会读取 `eino.context.window`。
- `prompt.Static`：在 `BeforeAgent` 把稳定 `text`/`file` 追加到 `runCtx.Instruction`。稳定内容位于提示词最开头，调用之间不会破坏前缀缓存。
- `prompt.Dynamic`：通过 `WrapModel` 包装模型，每次调用把新的 `<dynamic_context>` 消息追加到模型输入**最尾部**（system、历史、当前 user/tool 消息之后）。不修改原切片和 agent state，不写入 session 历史，因此稳定前缀可缓存、只有尾部变化。模板数据是 `prompt.DynamicData{Now, contextmeter.Snapshot}`。
- `compact.Component`：每个模型节点前测量 `state.Messages + state.ToolInfos`：
  - `compact_context` 在 `BeforeAgent` 注册一次后从首次调用起始终留在工具列表中，工具列表永不变化，工具定义前缀可稳定命中缓存
  - 低于 `soft_threshold`：不注入任何压缩提示
  - 达到 `soft_threshold`：用隐藏尾部提示告诉模型可在硬阈值前**主动调用** `compact_context(handoff)`
  - 达到 `hard_threshold`：隐藏尾部提示要求模型**必须立即调用** `compact_context(handoff)`
  - 模型调用 `compact_context(handoff=...)` 后，在同一个 ReAct loop 的**下一个模型节点之前**，`state.Messages` 变成 `[system 前缀] + [一条压缩后的 user 消息]`，其中包含交接文档及（默认）所有用户消息原文；`session.Plugin` 通过 `session.ReplaceHistory` 写 `messages_replaced` 事件，下一次顶层 run 也从它开始
  - 压缩后的 user 消息把完整用户消息转录保存在 `Extra`（`eino_ioc_user_messages`），之后再次压缩仍能保留所有用户消息，而不会嵌套上一次的组合提示词

`compact.Auditor`（或 `compact.AuditorFunc`）在交接文档应用后收到 `compact.Report{SessionID, Trigger, Handoff, UserTranscript, WindowTokens, UsedTokens, UsedPercent, ReplacedMessages, Timestamp}`；把 auditor 组件注册进 `compact.Component.Auditors` 即可写日志/trace。默认用户无感知：`compact_context` 的调用/结果事件标为 `kernel.Event.Internal`（raw stream 和 `kernel.Observer` 仍可见，`stream`/`callback` 默认跳过）。`session.Plugin` 永远不会持久化 `Event.Internal` 消息。如果不挂 `session.Plugin`，当前 ReAct loop 仍会替换 state，但 `messages_replaced` 不会跨顶层 run 持久化。

## HITL：提问与工具审批

HITL 沿用 DSH 的拆分：**模型主动提问**与**系统强制审批**是两条独立的 seam。第一版两者都是阻塞式：工具调用等待 answerer 返回，然后在同一个 ReAct loop 中继续；暂未使用 Eino checkpoint/interrupt resume。

```yaml
eino:
  approval:
    policy: ask                # ask | never
    tools: [delete_file, run_shell]
    reasons:
      delete_file: deleting files requires confirmation
    reason: this tool requires human approval   # fallback reason
```

注册服务和插件：`&hitl.Questions{}`、`&hitl.Approvals{}`、`&askuser.Component{}`、`&approval.Component{}`（以及 `&adkchat.Loop{}`）。`askuser`/`approval` 由 ioc 注入 `Loop.Handlers`，服务注入到插件里。

- `askuser.Component` 在 `BeforeAgent` 注册一次 `ask_user_question`，工具始终在工具列表中（前缀稳定/可缓存）。调用时阻塞在 `hitl.Questions.Ask`，answerer 返回后作为普通 JSON tool result `{"answers":[...]}` 回到 loop，继续同一个 ReAct 流程。
  - 每个问题包含 `id`、`question`，可选 `header`、`detail`、`multi_select` 和 `options: [{label, description?, recommended?}]`。
  - 推荐项用显式字段：`recommended: true`；推荐项必须排第一，且最多一个推荐项；label 不带 `(Recommended)` 后缀。
  - 回答项 `{id, selected: [...], custom?}`。`selected` 为空且无 `custom` 表示用户跳过；工具描述明确要求不要重试、不要当作许可。
  - 没有 answerer 时返回结构化错误 tool result `{ "error": "no_user_answerer", ... }`，不会挂起。
- `approval.Component` 是 typed middleware，不改变工具列表。匹配的工具调用在执行 body 前先调用 `hitl.Approvals.Request`。
  - 通过 `eino.approval.tools` 配置精确工具名；`policy: ask`（默认）会询问，`policy: never` 直接拒绝且不弹窗（适合 CI/无人值守）。
  - 结果封闭：`allowed-once`（唯一授权）/`rejected`/`cancelled`/`unavailable`。缺少 answerer、answerer 报错/panic、返回非法结果都变成 `unavailable`（fail-closed）。授权仅一次，下一次调用重新询问。
  - 非授权结果不会执行工具 body；模型收到普通 JSON tool result，例如 `{"error":"approval_rejected","code":"APPROVAL_REJECTED","message":"the user rejected tool \"delete_file\""}`，可以继续解释。包装覆盖 Invokable / Streamable / Enhanced Invokable / Enhanced Streamable 四种形式。
- Answerer：实现 `hitl.QuestionAnswerer` 和/或 `hitl.ApprovalAnswerer`（`hitl.Responder` 是组合接口），可以注册为 ioc 组件进入服务的 `Answerers`，也可以按 run 通过 `hitl.WithResponder(ctx, ui)` / `WithQuestionAnswerer` / `WithApprovalAnswerer` 注入。context answerer 优先；返回 `hitl.ErrNotHandled` 交给下一个。审批无 answerer → `unavailable` fail-closed；提问无 answerer → `hitl.ErrNoAnswerer`。
- 未来的 HTTP channel 可以直接作为 responder：调用 runtime 前设置 `ctx = hitl.WithResponder(ctx, channelResponder)`，answerer 内发 interaction 帧/SSE 事件并等待答案 POST，再返回。客户端断开会通过 context cancel 取消。
- 审计：把 `hitl.Auditor` 组件注册进服务。记录类型有 `question.asked`/`question.answered`/`approval.asked`/`approval.decided`；审批对共享 `RequestID`，带 `SessionID`、`RunID`、`ToolName`、`CallID`、`Reason`、`Arguments`、`Policy` 和结果。`adkruntime` 会把 `kernel.RunInfo{RequestID, SessionID}` 注入 context，服务自动填充 run/session 身份。

限制：阻塞等待会占用 run goroutine/连接；暂不支持跨进程重启的 pending interaction，也没有 timed `pending` 模式。这些需要 Eino interrupt/resume 或 pending projection 层。

## 运行时 agent：Definition → Factory → Registry/Router

ioc 路径适合“启动期配置一个 agent”；SaaS 场景则需要从数据按租户创建 agent，并在同一进程里管理多个 agent。`agent` 层把这些关注点分开：

```text
Definition（纯数据）  →  Factory（纯 Go + 共享依赖）  →  kernel.Runtime
        ↑                         ↑
        |                         |
  ioc 适配器 / DB loader    ToolRegistry / ModelBuilder / store / HITL 服务

可选：Registry（agentID@version）→ Router（实现 kernel.Runtime）→ 各 agent runtime
channel：不变，仍然只面对 kernel.Runtime
```

- `agent.Definition` 是纯 JSON/YAML 友好数据：`id`、`version`、`name`、`description`、`model`（沿用 `eino.chat` 的 `ChatConfig` 结构）、`instruction`、`max_iterations`、`enable_streaming`、`internal_tools`、`tools`（ToolRegistry 名称白名单）、`context_window`、`prompt`、`skills`、`compact`、`ask_user`、`approval`、`session`。不包含活对象和明文 secret（从 DB 构建时用你的 secret 注入/引用机制）。
- `agent.Factory` 是唯一的构造 recipe。不依赖 ioc/YAML；依赖显式字段：`Tools`、`SessionStore`、`Observers`、`Questions`、`Approvals`、`CompactAuditors`、可选 `ModelBuilder`。它用 `ChatConfig.NewChatModel`（或 `ModelBuilder`）建模型，按名字只解析该 agent 的工具，按固定顺序构造 per-agent middleware：**static prompt → skill → dynamic prompt → compact → askuser → approval**，然后 `adkchat.Loop.Build`，按需包 `session.Plugin` / `observer.Plugin`。上下文窗口与审批规则都是每个 runtime 独立的，而非全局。
- `agent.ToolRegistry` 按 `Info().Name` 注册工具，未知/重名会报错。`agent.Registry.Load(ctx, defs)` 先在内存中构建完整新快照，再原子替换；构建失败时旧快照保持可用。版本键为 `id@version`，`Resolve` 取最新，`ResolveVersion` 取指定版本。
- `agent.Router` 实现 `kernel.Runtime`：按 `kernel.Request.AgentID` 查 Registry 并转发；如果只有一个 agent，允许 `AgentID` 为空以兼容单 agent。它把会话键命名为 `agentID/sessionID`，因此多个 agent 可安全共享一个 session store。`kernel.Request` / `RunInfo` 新增 `AgentID`，HITL 审计记录也会带上。多 agent channel 无需修改：把 runtime 指向 `Registry.Router()` 即可。

DB 驱动用法（不经过 ioc/YAML）：

```go
tools, _ := agent.NewToolRegistry(allTools...)
factory := &agent.Factory{Tools: tools, SessionStore: store, Questions: questions, Approvals: approvals}
registry := agent.NewRegistry(factory)
if err := registry.Load(ctx, definitionsFromDB); err != nil { ... } // []*agent.Definition，可带 agentID/version
router := registry.Router() // kernel.Runtime
_ = router.Run(ctx, &kernel.Request{AgentID: "support", SessionID: "s-1", Messages: msgs}, emit)
```

ioc 适配器（YAML/DB 配置 → RuntimeHost → Factory）：注册 `&agentioc.RuntimeHost{}`，并按需注册共享工具组件、`kernel.SessionEventStore`、`&hitl.Questions{}`、`&hitl.Approvals{}`：

```yaml
eino:
  agents:
    definitions:
      - id: support
        version: "1"
        instruction: You are a concise support agent.
        tools: [search, read_file]
        ask_user: true
        session: true
        context_window: 300000
        model:
          base_url: https://api.minimaxi.com/v1
          api_key: ${MINIMAX_API_KEY}
          model: MiniMax-M4
          reasoning_effort: low
        prompt:
          static: { text: Follow the support handbook. }
        compact: { soft_threshold: 70, hard_threshold: 90 }
        approval:
          policy: ask
          tools: [read_file]
```

`RuntimeHost.AfterPropertiesSet` 只负责绑定参数和共享依赖，然后调用 `agent.Registry.Load`；`RuntimeHost.Runtime` 是 Router。channel 无需改动。单 agent 的 RuntimeHost 可以不传 `Request.AgentID`；多个 definition 时必须指定。

多 agent 协作（Eino `AgentTool`/DeepAgent）是另一个未来能力；`Registry/Router` 解决的是多个独立 agent 的路由与隔离。`Definition` 当前覆盖内置 middleware；自定义 middleware 顺序/钩子仍需 Go 代码通过 primitive/Factory 扩展。现有 codeviewer demo 仍走旧的 ioc 直接装配 loop 路径，保持兼容；DB 驱动/多 agent 推荐走新路径。

## Session 加载（`session`）

Session 加载参考 Eino ADK 尚未发布的 0.10 session 契约（查看 `v0.10.0-alpha.35`）：append-only typed event log + replay。eino-ioc 实现当前消息历史所需的最小子集：

```go
type SessionEventKind string // SessionEventMessage、SessionEventMessagesReplaced
type SessionEvent struct {
	EventID          string
	TurnID           string
	Timestamp        time.Time
	Kind             SessionEventKind
	Message          *schema.AgenticMessage
	MessagesReplaced *[]*schema.AgenticMessage
}
type SessionEventStore interface {
	LoadEvents(ctx, sessionID string, req *LoadSessionEventsRequest) (*LoadSessionEventsResult, error)
	AppendEvents(ctx, sessionID string, events []*SessionEvent) error
}
```

`LoadSessionEventsRequest` 带上游同样的 `After`、`Limit`、`Reverse`、`Kinds`；`session.ReplayMessages` 应用 message / replacement 事件，`session.LoadMessages` 沿 `Next` 翻页。

- `session.JSONLStore`（文件存储插件）：每个 session 一个 append-only 的 JSON Lines 文件 `<dir>/<hex(sessionID)>.jsonl`，每行一个 `SessionEvent` JSON，`O_APPEND` 写入并 `fsync`，已有行永不改写；`session.InMemoryStore`（零值可用）用于测试/原型。两者都实现 `kernel.SessionEventStore`；`FileStore` / `NewFileStore` 是 JSONL 存储的兼容别名。
- 之后无论接数据库还是对象存储，只需实现 `kernel.SessionEventStore`（`LoadEvents` / `AppendEvents`）并传给 `session.Plugin.Store`；`session.SelectEvents` 可复用 `After` / `Limit` / `Reverse` / `Kinds` 游标语义。
- `session.Plugin` 实现 `kernel.RuntimePlugin`：按 `req.SessionID` 加载历史，前置到 `req.Messages`，可选执行 `Compactor`，运行 runtime，成功后追加本轮输入/输出事件；同一 session 在进程内串行执行。
- 流式输出用 `Event.StreamID`（`adkruntime` 为每个 MessageOutput 流设置）＋ `schema.ConcatAgenticMessages` 聚合后写入历史；调用方收到的事件流不变。
- `Store == nil` 或 `SessionID == ""` 时为 pass-through，不修改调用方的 request。
- Eino 0.10 正式发布后，计划把存储交给 runner 原生 session 支持并退役 `session.Plugin`；事件/存储命名刻意与上游一致，迁移保持局部化。

```go
store, _ := session.NewJSONLStore("./sessions")
// 把 store、&session.Plugin{}、&observer.Plugin{} 注册为 ioc 组件；
// Plugins []kernel.RuntimePlugin `wire:""` 的宿主会同时收到这两个插件。
```

## 示例：codeviewer HITL CLI

[`examples/codeviewer`](examples/codeviewer/README.md) 是一个可运行的端到端 demo：终端 CLI channel + 真实 MiniMax 模型，查看一个小型 Go 示例仓库。它演示了带显式 `recommended` 选项的 `ask_user_question`、每次 `read_file` 的强制审批、跨轮 session JSONL 持久化，以及 CLI 作为 `hitl.Responder` 的完整链路。

真实运行记录见 [`examples/codeviewer/transcripts/live-demo.txt`](examples/codeviewer/transcripts/live-demo.txt) 和 [`live-demo-followup.txt`](examples/codeviewer/transcripts/live-demo-followup.txt)（路径已脱敏）。运行方式见 demo README；仓库不保存任何 API key。

## 限制

- 只支持 agentic 路径：`model.AgenticModel`、`*schema.AgenticMessage`、`adk.TypedRunner[*schema.AgenticMessage]`；旧 `model.BaseChatModel` / `*schema.Message` 兼容已移除。
- `ChatModelComponent` 使用 `agenticopenai.NewChatModel`（Chat Completions）适配器，固定前缀 `eino.chat`；尚未接入 `agenticopenai.NewResponsesModel`。
- `adkchat.Loop` 固定前缀 `eino.loop`，插件名 `adk-chat`，并接受可选 middleware `Handlers`；新 loop 就是新的 `kernel.Loop` 实现。
- Skill：`skill.DirBackend` 直接扫描本地目录，`skill.RemoteBackend` 走一个有文档的 HTTP JSON 契约（list + get）；fork 模式需要 `AgentHub` / `ModelHub`；skill 的辅助文件只有在你额外挂上 Eino filesystem middleware 后才可访问。
- `reasoning_effort` 经 `ExtraFields` 作为顶层字段透传；provider 特有值不做校验。
- agentic 消息的角色在 `TypedMessageVariant.AgenticRole`；工具调用/结果是 content blocks，所以 `kernel.Event` 不再单独带 `ToolName`。
- 预算是调用间的软上限，不是请求超时。
- 上下文用量是估算值（默认 `JSON 字节 / 4`），不是 provider tokenizer；动态提示/压缩阈值可能偶尔提前或滞后触发。硬阈值流程依赖模型遵循 `compact_context(handoff)` 的强制指令。
- `compact_context` 默认通过 `eino.loop.internal_tools` 隐藏；如果修改 `eino.compact.tool_name`，记得把新名字加进 `internal_tools`，否则内部 tool 事件不会隐藏。
- HITL 是阻塞式、进程内的，不跨重启持久化；审批不能用 `ask_user_question` 代替，`approval` middleware 是唯一的授权路径。
- `agent.Definition` 只覆盖内置 middleware；自定义 middleware/subagent 编排仍需 Go 代码。`Registry` 是进程内实现（无分布式注册中心/缓存）；`RuntimeHost` 当前在启动时加载 definitions；DB 刷新可直接在业务代码里调用 `Registry.Load`。
- `session.JSONLStore` 仅限单进程（没有跨进程锁/文件锁）；崩溃可能留下不完整的尾行，`LoadEvents` 会带行号报告损坏行，便于检查/截断。session 插件目前只实现 message / messages_replaced 事件，不包含上游的 rollback、branching 等事件类型。
- 中间层只做初始化后的包装；不要用它改变 `model.AgenticModel` 接口。

## 开发与许可

```bash
go test ./... -count=1
go vet ./...
```

测试全部用 `httptest` 和本地 stub，不需要网络或 API key。Apache License 2.0。
