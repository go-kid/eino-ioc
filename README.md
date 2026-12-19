# eino-ioc

[English](README.md) | [中文](README_zh.md)

[CloudWeGo Eino](https://github.com/cloudwego/eino) integration helpers for [go-kid/ioc](https://github.com/go-kid/ioc).

> **v0.2 direction**: eino-ioc is the pluginized assembly shell around Eino agents — **channel + runtime + loop plugin** plus replaceable seams (sessions, compaction, observer, model middleware). See [docs/architecture.md](docs/architecture.md).

This scaffold now uses Eino agentic messages only: `model.AgenticModel` / `*schema.AgenticMessage` (eino-ext `agenticopenai`). The classic `model.BaseChatModel` / `*schema.Message` adapters are intentionally not supported.

| Helper | What it does |
|---|---|
| `ChatModelComponent` | Binds the `eino.chat` config subtree to an OpenAI-compatible Eino **AgenticModel** (`agenticopenai.ChatModel`) and exposes it as `model.AgenticModel` |
| `QualifiedModel` | Gives an agentic model an ioc qualifier / component name: fast vs. deep models without boilerplate |
| `ModelPostProcessor` | ioc `ComponentPostProcessor` that decorates every `model.AgenticModel` (tracing, retry, budget, ...) |
| `CountingModel` | A tiny middleware example that counts Generate/Stream calls |
| `TokenBudget`, `BudgetModel` | A total-token budget guard, checked before each model call |
| `NewBudgetPostProcessor` | Convenience: one post-processor + one budget shared by all models |
| `loop/adkchat.Loop` | The built-in `kernel.Loop` plugin: builds an ADK `TypedChatModelAgent` from the injected AgenticModel, tools and `eino.loop` config (chat, or ReAct with tools) |
| `skill` | Official Eino skill middleware integration: `skill.DirBackend` scans `<dir>/*/SKILL.md`, `skill.RemoteBackend` talks HTTP to a central prompt repository; `skill.Component` is an injectable typed middleware (backend or `eino.skill.dirs`), wired through `adkchat.Loop.Handlers` |
| `adkruntime` | Low-level adapter: typed ADK `Runner` (`*schema.AgenticMessage`) → `kernel.Runtime` |
| `kernel` | Contracts: `Request`, `Event`, `Runtime`, `Loop`, `Channel`, `RuntimePlugin`, `SessionEventStore`, `Compactor`, `Observer` |
| `channel/cli` | Reusable terminal channel: interactive REPL and one-shot `RunOnce`; renders assistant/tool events; implements `hitl.Responder` with numbered questions + `(recommended)` marker and one-shot approval `y/N` prompts |
| `agent` | Runtime agent assembly layer: pure-data `Definition`; `Factory` (pure Go, no ioc/YAML) building a per-agent `kernel.Runtime`; `ToolRegistry` allow-list; atomic `Registry` (`ID@Version`) and `Router` (`kernel.Runtime`, `Request.AgentID` routing, `agent/session` scoping) |
| `agent/ioc` | Optional ioc adapter `RuntimeHost`: binds `eino.agents.definitions` and shared tools/store/HITL/observer components, calls `agent.Registry`/`Factory`, exposes a Router; no construction logic of its own |
| `stream` | Typed consumer layer: `Normalize(kernel.Event)` → `stream.Event` (`KindText` / `KindReasoning` / `KindToolCall` / `KindToolResult` / `KindDone`); `Run` accumulates a `stream.Result` |
| `callback` | Thin callback facade: `callback.Run(ctx, rt, req, callback.Handlers{OnStart, OnStreamingText, OnReasoning, OnToolCall, OnToolResult, OnDone})` |
| `observer` | `observer.Plugin` — a `kernel.RuntimePlugin` that invokes `kernel.Observer` (`OnRunStart` / `OnEvent` / `OnRunEnd`) around each Run |
| `session` | Session history loading: `kernel.SessionEventStore` (event log), `session.JSONLStore` / `session.InMemoryStore`, `session.Plugin` runtime plugin, `ReplayMessages` / `LoadMessages` helpers |
| `contextmeter` | Shared context-window meter: `eino.context.window` (default 300000), `Snapshot{Window, Used, Remaining, UsedPercent}`; optional `Estimator` in code |
| `prompt` | `prompt.Static` appends stable text/file to the instruction at the prompt start; `prompt.Dynamic` appends a Go-templated `<dynamic_context>` message to the model-input tail via `WrapModel` (never persisted) |
| `compact` | Middleware + always-present `compact_context(handoff)` tool: 70% soft tail hint, 90% forced compaction, next-model-node state replacement, `messages_replaced` persistence, user transcript, `Auditor` reports; internal tool events marked `kernel.Event.Internal` |
| `hitl` | Blocking HITL seams: `Questions` / `Approvals` services, `QuestionAnswerer` / `ApprovalAnswerer` / `Responder` chains, context-scoped answerers, `Auditor`; closed outcomes `allowed-once` / `rejected` / `cancelled` / `unavailable`; fail-closed approvals |
| `askuser` | Model-facing `ask_user_question` tool middleware: structured questions + options with explicit `recommended` flag (recommended option first), `multi_select`, custom answers, skipped semantics, blocking answer; tool always present |
| `approval` | System-enforced tool approval middleware (`eino.approval`): policy `ask`/`never`, exact tool list + reasons; wraps all four Eino tool-call forms; only `allowed-once` runs the tool; refusals are model-visible JSON tool results with `APPROVAL_*` codes; audit asked/decided pair |

Requires Go 1.22+ (agenticopenai requires Go 1.22). Developed and tested against `eino v0.9.24`, `eino-ext/components/model/agenticopenai v0.2.5` and `go-kid/ioc v1.6.5-0.20261218161138-bff29b77312b`.

## Install

```bash
go get github.com/go-kid/eino-ioc
```

## Three consumption layers

The runtime output is the same raw event stream in every case; pick the layer that matches the job:

1. **Raw event stream (core).** `kernel.Runtime.Run(ctx, req, emit)` emits `kernel.Event` values straight from the runtime. `EventMessage` carries `*schema.AgenticMessage` (all `ContentBlocks` intact); `EventDone` carries usage. Maximum control, zero convenience.
2. **Typed stream + result (`stream`).** `stream.Run(ctx, rt, req, onEvent)` classifies `ContentBlocks` into small typed events and accumulates a `stream.Result`.
   - `KindText` → `Event.Text`; `KindReasoning` → `Event.Reasoning`
   - `KindToolCall` → `Event.ToolCall` (`CallID`, `Name`, `Arguments`)
   - `KindToolResult` → `Event.ToolResult` (`CallID`, `Name`, `Text`, `Raw`)
   - `KindDone` → `Event.Usage`
   - `stream.Normalize(kernel.Event) []stream.Event` is available if you already have raw events; `Event.Raw` always keeps the original kernel event.
   - `stream.Result` contains `Text`, `Reasoning`, `ToolCalls`, `ToolResults`, `Messages`, `Usage`.
3. **Callback facade (`callback`).** `callback.Run(ctx, rt, req, callback.Handlers{...})` dispatches those typed events to optional function fields: `OnStart`, `OnStreamingText`, `OnReasoning`, `OnToolCall`, `OnToolResult`, `OnDone`. Nil handlers are skipped; returning an error from a handler stops the run. It returns the same `stream.Result`, so you can write text as it arrives and still inspect the final aggregate.

```go
var reply strings.Builder
res, err := callback.Run(ctx, rt, req, callback.Handlers{
	OnStreamingText: func(_ context.Context, delta string) error {
		_, err := reply.WriteString(delta)
		return err
	},
	OnReasoning: func(_ context.Context, delta string) error {
		return nil // optionally stream reasoning to the client
	},
	OnToolCall: func(_ context.Context, call stream.ToolCall) error {
		fmt.Println("tool call:", call.Name, call.Arguments)
		return nil
	},
})
```

`observer.Plugin` is the fixed-point observer wiring: put it in the runtime plugin chain (`Plugins []kernel.RuntimePlugin`) and it invokes every injected `kernel.Observer` at `OnRunStart`, `OnEvent` and `OnRunEnd`. Observers are read-only taps for logs/tracing/metrics; they do not rewrite requests and do not write transport responses.

## Quick start: config -> agentic model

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
	Model model.AgenticModel `wire:""`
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
		[]*schema.AgenticMessage{schema.UserAgenticMessage("Hello!")})
	fmt.Println(msg, err)
}
```

`ChatModelComponent` embeds `model.AgenticModel` and builds `*agenticopenai.ChatModel` in `AfterPropertiesSet(ctx)` via `agenticopenai.NewChatModel`. ioc has no constructor injection, so the lifecycle callback is the natural place to construct it. Text lives in `AgenticMessage.ContentBlocks` (`AssistantGenText`), and tool calls/results are content blocks too.

To use a different config prefix, declare your own tiny component:

```go
type MyModel struct {
	model.AgenticModel
	Cfg *einoioc.ChatConfig `prefix:"my.chat"`
}
func (m *MyModel) AfterPropertiesSet(ctx context.Context) error {
	cm, err := m.Cfg.NewChatModel(ctx)
	m.AgenticModel = cm
	return err
}
```

## Several models: qualifiers

```go
fast := einoioc.NewQualifiedModel(fastModel, "fast")
deep := einoioc.NewQualifiedModel(deepModel, "deep")

type Router struct {
	Fast model.AgenticModel   `wire:",qualifier=fast"`
	Deep model.AgenticModel   `wire:",qualifier=deep"`
	All  []model.AgenticModel `wire:""`
}

a, _ := ioc.Run(app.SetComponents(&Router{}, fast, deep))
```

`QualifiedModel` implements ioc `Qualifier()` and `Naming()`. ioc rejects two components with the same component name, so every qualifier must be unique. Set `ComponentName` on the wrapper if you need a name different from the qualifier.

## AOP: decorate every agentic model

```go
pp := einoioc.NewModelPostProcessor(func(next model.AgenticModel) model.AgenticModel {
	return einoioc.NewCountingModel(next)
})
a, _ := ioc.Run(app.SetComponents(&root, &einoioc.ChatModelComponent{}, pp), ...)
```

`ModelPostProcessor` is a regular ioc `ComponentPostProcessor`: after a `model.AgenticModel` component is initialized, its `Middleware` may return a decorated replacement. Consumers then receive the wrapper. The same hook can add tracing, caching, retry or the token budget below to every model in the application.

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

Or let the post-processor share a single budget across all models:

```go
pp, budget := einoioc.NewBudgetPostProcessor(50_000)
a, _ := ioc.Run(app.SetComponents(&root, &einoioc.ChatModelComponent{}, pp), ...)
```

`TokenBudget` counts provider-reported `ResponseMeta.TokenUsage.TotalTokens` (reasoning tokens included). The cap is checked **before** each call, so the last successful call may cross the limit slightly. For `Stream`, usage chunks are accounted as they arrive through `schema.StreamReaderWithConvert`. If a provider does not report usage, the budget sees 0 tokens for that call.

## Loop plugins: chat / ReAct via `kernel.Loop`

A loop is a build-time plugin: it owns or receives its dependencies, builds the ADK agent, and returns a `kernel.Runtime`. The built-in `loop/adkchat.Loop` is a `kernel.Loop` implementation: without tools it is a chat loop; with tools the ADK `ChatModelAgent` runs its ReAct loop. New loops (for example DeepAgent) are added as new `kernel.Loop` implementations.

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

`adkchat.Loop` injects `Model model.AgenticModel`, all registered tools through `[]tool.BaseTool` (optional slice), and optional config from `eino.loop`. It implements `Qualifier()`; with multiple loop plugins select it using the `wire:",qualifier=adk-chat"` field tag. Every registered tool is passed to the ADK agent automatically; combine with ioc `ConditionalComponent` to enable tools by configuration. Run the runtime with `kernel.Request{Messages: []*schema.AgenticMessage{...}}`; a complete compilable example is in `examples/agent`.

`adkchat.Loop` also accepts optional `Handlers []adk.TypedChatModelAgentMiddleware[*schema.AgenticMessage]`; ioc interface-slice injection lets official Eino middleware components (for example `skill.Component`) be attached without touching the loop. `kernel.RuntimePlugin` is the per-run decorator seam (`Wrap(next Runtime) Runtime`); `kernel.Loop` selects/builds the loop. They are separate plugin points.

## Skills (`skill`)

Eino's official `adk/middlewares/skill` middleware injects the Skills System instruction and a skill tool; the tool is backed by Eino's `skill.Backend` interface (`List` / `Get`). eino-ioc wires that middleware as an ioc plugin:

- `skill.DirBackend`: local directory backend. Like Eino's filesystem skill backend it scans only immediate subdirectories of each configured dir and reads `<dir>/<skill>/SKILL.md`; frontmatter is parsed with `yaml` (`name`, `description`, `context`, `agent`, `model`) and the markdown body becomes `Skill.Content`. Multiple dirs are merged; duplicate names, missing names and malformed frontmatter are errors. It implements Eino's `skill.Backend` directly, so it does not require the heavy eino-ext local filesystem backend.
- `skill.Component`: an ioc component embedding `adk.TypedChatModelAgentMiddleware[*schema.AgenticMessage]`. After initialization it builds `skill.NewTyped` from the injected `skill.Backend` (highest precedence) or `eino.skill.dirs` (using `DirBackend`). `AgentHub` and `ModelHub` can be injected for `fork` / `fork_with_context` skills; inline skills need neither.
- `skill.RemoteBackend`: HTTP adapter for a central skill/prompt repository. Config: `BaseURL`, `HTTPClient`, `Headers` (for bearer tokens etc.), `ListPath` (default `/skills`) and `GetPath` (default `/skills/{name}`, with `{name}` URL-escaped). `List` accepts a JSON array or `{"skills":[...]}` of frontmatter objects; `Get` reads a flat object with frontmatter fields + `content` + optional `base_directory`. Any non-2xx status is an error. If a repository uses a different wire format, implement Eino's `skill.Backend` directly.
- `adkchat.Loop.Handlers []adk.TypedChatModelAgentMiddleware[*schema.AgenticMessage]` (optional ioc slice) is passed to `TypedChatModelAgentConfig.Handlers`. Register `&skill.Component{}` and it is attached automatically.

```yaml
eino:
  skill:
    dirs: [./skills]           # immediate subdirs, each with SKILL.md
    skill_tool_name: skill     # optional; Eino default is skill
```

```go
// With dirs from config, or inject a skill.Backend component.
ioc.Run(app.SetComponents(
	host, &einoioc.ChatModelComponent{}, &adkchat.Loop{}, &skill.Component{},
), ...)
```

Use the HTTP adapter with a central repository:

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

Other custom backends only implement Eino's `skill.Backend` (inject as a component into `skill.Component.Backend`):

```go
type MyBackend struct{}
func (MyBackend) List(ctx context.Context) ([]skill.FrontMatter, error) { ... }
func (MyBackend) Get(ctx context.Context, name string) (skill.Skill, error) { ... }
```

Skills default to inline mode. For `fork` / `fork_with_context` skills inject `AgentHub` and `ModelHub`. The skill content receives its absolute `BaseDirectory`; add Eino filesystem middleware as another handler if the agent should read supporting files or run scripts.

## Prompts, context metering and compaction

`contextmeter.Meter` is a shared regular ioc component; `prompt.*` and `compact.Component` are typed middleware/handler components. Register them and ioc wires the middleware into `adkchat.Loop.Handlers` and injects the shared meter.

```yaml
eino:
  context:
    window: 300000              # default 300k
  prompt:
    static:
      text: |
        You are a concise assistant with stable project rules.
      # file: ./prompts/stable.md  # optional; appended after text
    dynamic:
      role: user                # or system; default user
      text: |
        Current time: {{ .Now.Format "2006-01-02 15:04:05 MST" }}
        Context window: {{ .Used }}/{{ .Window }} tokens ({{ printf "%.1f" .UsedPercent }}%), {{ .Remaining }} remaining
  compact:
    soft_threshold: 70          # fraction 0.70 or percent 70; default 0.70
    hard_threshold: 90          # default 0.90
    include_user_messages: true # true = handoff + verbatim user transcript; false = pure handoff
    tool_name: compact_context
  loop:
    internal_tools: [compact_context] # default; hidden from stream/callback
```

- `contextmeter.Meter`: one shared window for thresholds and dynamic prompt values. `Snapshot` has `Window`, `Used`, `Remaining`, `UsedPercent`; the default estimator is a rough JSON-byte/4 heuristic (CJK over-estimates; replace `Estimator` in code if exact tokenization matters). Register `&contextmeter.Meter{}` to use `eino.context.window`.
- `prompt.Static`: appends stable `text`/`file` content to `runCtx.Instruction` in `BeforeAgent`. Stable content stays at the prompt start, so it does not invalidate prefix caches between calls.
- `prompt.Dynamic`: wraps the model (`WrapModel`) and appends a new `<dynamic_context>` message to the **tail** of each model input, after system, history and the current user/tool message. The original slice and agent state are not modified and the block is never stored in session history, so prefix caching keeps the stable prefix and only the suffix varies. Template data is `prompt.DynamicData{Now, contextmeter.Snapshot}`.
- `compact.Component`: before each model node it measures `state.Messages + state.ToolInfos`:
  - `compact_context` is added once in `BeforeAgent` and stays in the tool list from the first call on; the tool list never changes, so the tool-definition prefix remains cacheable
  - below `soft_threshold`: no compaction notice is injected
  - at/above `soft_threshold`: a hidden tail notice says the model **may** call `compact_context(handoff)` before the hard threshold
  - at/above `hard_threshold`: a hidden tail notice says the model **must** call `compact_context(handoff)` now
  - the model calls `compact_context(handoff=...)`; before the **next model node in the same ReAct loop**, state.Messages becomes `[system prefix] + [one compacted user message]` containing the handoff and (by default) all user messages verbatim; `session.Plugin` persists a `messages_replaced` event through `session.ReplaceHistory`. The next top-level run also starts from it.
  - the compacted context message stores the full user transcript in its `Extra` (`eino_ioc_user_messages`) so later compactions keep all user messages without nesting the previous combined prompt.

`compact.Auditor` (or `compact.AuditorFunc`) receives `compact.Report{SessionID, Trigger, Handoff, UserTranscript, WindowTokens, UsedTokens, UsedPercent, ReplacedMessages, Timestamp}` after a handoff is applied. Register auditor components in `compact.Component.Auditors` for logs/trace. Handoff is user-invisible by default: compact tool call/result events are `kernel.Event.Internal` (raw stream and `kernel.Observer` still see them; `stream`/`callback` skip them). `session.Plugin` never persists `Event.Internal` messages. Without `session.Plugin`, state still compacts in the current ReAct loop, but `messages_replaced` is not persisted across top-level runs.

## Human-in-the-loop: questions and tool approval

HITL follows DSH's split between **model-initiated questions** and **system-enforced approvals**. Both are blocking seams: the tool call waits for an answerer, then the same ReAct loop continues. This first version does not use Eino checkpoint/interrupt resume yet.

```yaml
eino:
  approval:
    policy: ask                # ask | never
    tools: [delete_file, run_shell]
    reasons:
      delete_file: deleting files requires confirmation
    reason: this tool requires human approval   # fallback reason
```

Register the services and plugins: `&hitl.Questions{}`, `&hitl.Approvals{}`, `&askuser.Component{}`, `&approval.Component{}` (alongside `&adkchat.Loop{}`). `askuser` and `approval` are injected into `Loop.Handlers`; the services are injected into the plugins.

- `askuser.Component` registers `ask_user_question` once in `BeforeAgent`; the tool is always in the tool list (stable prefix/cache). A call blocks in `hitl.Questions.Ask` until an answerer returns and then becomes an ordinary JSON tool result (`{"answers":[...]}`), so the same ReAct loop continues.
  - Each question has `id`, `question`, optional `header`, `detail`, `multi_select`, and `options: [{label, description?, recommended?}]`.
  - A recommendation is explicit: set `recommended: true`; the recommended option must be first and at most one option may be recommended. Labels stay clean (no `(Recommended)` suffix).
  - Answer items are `{id, selected: [...], custom?}`. Empty `selected` + no `custom` means the user skipped that question; the tool description says not to retry it or treat a skip as permission.
  - With no answerer, the tool returns a structured error tool result `{ "error": "no_user_answerer", ... }` rather than hanging.
- `approval.Component` is a typed middleware; it never changes the tool list. Before a matching tool body runs it asks `hitl.Approvals.Request`.
  - Configure matching exact tool names with `eino.approval.tools`; `policy: ask` (default) prompts, while `policy: never` rejects deterministically without prompting (CI/unattended).
  - Outcomes are closed: `allowed-once` (the only grant), `rejected`, `cancelled`, `unavailable`. Missing answerers, answerer errors/panics and invalid outcomes all become `unavailable` (fail closed). Grants are one-shot; the next call asks again.
  - Non-grants never run the tool body. The model receives a normal JSON tool result such as `{"error":"approval_rejected","code":"APPROVAL_REJECTED","message":"the user rejected tool \"delete_file\""}`; the agent can explain and continue. Wrapped forms: Invokable, Streamable, Enhanced Invokable and Enhanced Streamable.
- Answerers: implement `hitl.QuestionAnswerer` and/or `hitl.ApprovalAnswerer` (`hitl.Responder` is the combined interface), either as ioc components in the service's `Answerers` slice or per run via `hitl.WithResponder(ctx, ui)` / `WithQuestionAnswerer` / `WithApprovalAnswerer`. A context answerer runs first; returning `hitl.ErrNotHandled` delegates to the next. For approvals, no answerer is fail-closed `unavailable`; for questions it is `hitl.ErrNoAnswerer`.
- A future HTTP channel can be the responder: set `ctx = hitl.WithResponder(ctx, channelResponder)`, emit an interaction frame/SSE event from the answerer, wait for the answer POST, then return. Client disconnect cancels via context.
- Audit: register `hitl.Auditor` components in the services. Records use `question.asked` / `question.answered` and `approval.asked` / `approval.decided`; approval pairs share a `RequestID` and carry `SessionID`, `RunID`, `ToolName`, `CallID`, `Reason`, `Arguments`, `Policy`, and the outcome. `adkruntime` injects `kernel.RunInfo{RequestID, SessionID}` into the context so services fill run/session identity automatically.

Limitations: blocking waits keep the run goroutine/connection open; there is no durable pending interaction across process restarts and no timed `pending` mode yet. Those need the Eino interrupt/resume or a pending-projection layer.

## Runtime agents: Definition -> Factory -> Registry/Router

The ioc path is convenient for one startup-time agent, but SaaS runtimes need per-tenant agents created from data and multiple agents in one process. The `agent` layer keeps those concerns separate:

```text
Definition (pure data)  ->  Factory (pure Go + shared deps)  ->  kernel.Runtime
        ^                         ^
        |                         |
  ioc adapter / DB loader    ToolRegistry / ModelBuilder / stores / HITL services

optional: Registry (agentID@version) -> Router (implements kernel.Runtime) -> agent runtimes
channel: unchanged; it still only talks to kernel.Runtime
```

- `agent.Definition` is plain JSON/YAML-friendly data: `id`, `version`, `name`, `description`, `model` (the existing `eino.chat` `ChatConfig` shape), `instruction`, `max_iterations`, `enable_streaming`, `internal_tools`, `tools` (allow-list of registry names), `context_window`, `prompt`, `skills`, `compact`, `ask_user`, `approval`, `session`. It carries no live objects and no plaintext secrets (use your secret injection/ref mechanism when building config).
- `agent.Factory` is the single construction recipe. It has no ioc/YAML dependency; dependencies are explicit fields (`Tools`, `SessionStore`, `Observers`, `Questions`, `Approvals`, `CompactAuditors`, optional `ModelBuilder`). It builds the model via `ChatConfig.NewChatModel` (or `ModelBuilder`), resolves only the agent's named tools, instantiates per-agent middleware in fixed order **static prompt -> skill -> dynamic prompt -> compact -> askuser -> approval**, builds `adkchat.Loop`, and optionally wraps `session.Plugin` / `observer.Plugin`. Context windows and approval rules are per runtime, not global.
- `agent.ToolRegistry` registers tools by `Info().Name`; unknown/duplicate names are errors. `agent.Registry.Load(ctx, defs)` builds a complete new snapshot before atomically swapping; a failed load leaves the previous snapshot active. Versions are keyed `id@version`; `Resolve` returns the latest, `ResolveVersion` a specific one.
- `agent.Router` implements `kernel.Runtime`. It resolves `kernel.Request.AgentID` against the registry and forwards the request; if there is exactly one agent, an empty `AgentID` is allowed for single-agent compatibility. It namespaces the session key as `agentID/sessionID` so agents can share one session store safely. `kernel.Request`/`RunInfo` now carry `AgentID`, and HITL audit records include it. A multi-agent channel therefore needs no change: point it at `Registry.Router()` instead of one agent runtime.

DB-driven usage (no ioc, no YAML):

```go
tools, _ := agent.NewToolRegistry(allTools...)
factory := &agent.Factory{Tools: tools, SessionStore: store, Questions: questions, Approvals: approvals}
registry := agent.NewRegistry(factory)
if err := registry.Load(ctx, definitionsFromDB); err != nil { ... } // []*agent.Definition, can include agentID/version
router := registry.Router() // kernel.Runtime
_ = router.Run(ctx, &kernel.Request{AgentID: "support", SessionID: "s-1", Messages: msgs}, emit)
```

ioc adapter (YAML/DB config -> RuntimeHost -> Factory): register `&agentioc.RuntimeHost{}` plus shared tool components, a `kernel.SessionEventStore`, `&hitl.Questions{}`, `&hitl.Approvals{}` as needed:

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

`RuntimeHost.AfterPropertiesSet` only binds parameters and shared dependencies, then calls `agent.Registry.Load`; it builds a Router in `RuntimeHost.Runtime`. Channels still consume a runtime unchanged. For single-agent `RuntimeHost`, `Request.AgentID` may be omitted; with multiple definitions it is required.

Subagent/agent-to-agent collaboration (Eino `AgentTool`/DeepAgent) is a separate future capability; `Registry/Router` covers multiple independent agents. `Definition` currently covers the built-in middleware above; custom middleware ordering/hooks are still code-level via primitives/Factory extensions. The existing codeviewer demo uses the older direct ioc loop wiring and remains compatible; the new path is recommended for DB-driven and multi-agent runtimes.

## Session loading (`session`)

Session loading follows the shape of Eino ADK's unreleased 0.10 session contract (inspected at `v0.10.0-alpha.35`): an append-only typed event log plus replay. eino-ioc implements the subset needed for message history:

```go
type SessionEventKind string // SessionEventMessage, SessionEventMessagesReplaced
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

`LoadSessionEventsRequest` carries `After`, `Limit`, `Reverse`, `Kinds` like upstream. `session.ReplayMessages` applies message and replacement events; `session.LoadMessages` follows `Next` pages.

- `session.JSONLStore` (the file store plugin) writes one append-only JSON Lines file per session at `<dir>/<hex(sessionID)>.jsonl`: one JSON-encoded `SessionEvent` per line, appended with `O_APPEND` and fsynced; existing lines are never rewritten. `session.InMemoryStore` (zero value usable) is the test/prototype store. Both implement `kernel.SessionEventStore`; `FileStore` / `NewFileStore` remain aliases for the JSONL store.
- Any database or object-store adapter only needs to implement `kernel.SessionEventStore` (`LoadEvents` / `AppendEvents`) and pass the store to `session.Plugin.Store`; `session.SelectEvents` can be reused for the `After` / `Limit` / `Reverse` / `Kinds` cursor semantics.
- `session.Plugin` implements `kernel.RuntimePlugin`: on `req.SessionID` it loads history, prepends it to `req.Messages`, optionally runs `Compactor`, runs the runtime, then appends the new input/output events after a successful run. Runs for the same session are serialized inside the process.
- Streaming output is aggregated for history with `Event.StreamID` (set by `adkruntime` for each MessageOutput stream) and `schema.ConcatAgenticMessages`; caller-facing events are unchanged.
- If `Store` is nil or `SessionID` is empty, the plugin is a pass-through. The caller's request is not mutated.
- When Eino 0.10 is released, the plan is to feed the runner's native session support and retire `session.Plugin`; the event/store names intentionally mirror upstream so the migration stays localized.

```go
store, _ := session.NewJSONLStore("./sessions")
// Register store, &session.Plugin{} and &observer.Plugin{} as ioc components.
// A host with Plugins []kernel.RuntimePlugin `wire:""` receives both plugins.
```

## Example: codeviewer HITL CLI

[`examples/codeviewer`](examples/codeviewer/README.md) is a runnable end-to-end demo: a read-only code viewer over a small Go sample, driven by a terminal CLI channel and a real MiniMax model. It demonstrates `ask_user_question` with an explicit `recommended` option, forced approval on every `read_file`, session JSONL persistence across turns, and the CLI as `hitl.Responder`.

The live terminal transcripts are in [`examples/codeviewer/transcripts/live-demo.txt`](examples/codeviewer/transcripts/live-demo.txt) and [`live-demo-followup.txt`](examples/codeviewer/transcripts/live-demo-followup.txt) (paths sanitized). See the demo README for run commands; no API key is stored in the repository.

## Limits and notes

- Only the agentic path is supported: `model.AgenticModel`, `*schema.AgenticMessage`, `adk.TypedRunner[*schema.AgenticMessage]`. Legacy `model.BaseChatModel` / `*schema.Message` components are intentionally omitted.
- `ChatModelComponent` uses the `agenticopenai.NewChatModel` (Chat Completions) adapter and the fixed prefix `eino.chat`. `agenticopenai.NewResponsesModel` is not wired yet.
- `adkchat.Loop` uses the fixed prefix `eino.loop` and plugin name `adk-chat`, and accepts optional middleware `Handlers`. Other loop plugins can be added as new `kernel.Loop` implementations.
- Skills: `skill.DirBackend` scans local directories directly and `skill.RemoteBackend` uses a small documented HTTP JSON contract (list + get); fork modes need `AgentHub` / `ModelHub`; skill supporting files are only accessible if you also attach Eino filesystem middleware.
- `reasoning_effort` is passed through as an `ExtraFields` top-level field; provider-specific values are not validated.
- For agentic messages, `TypedMessageVariant.AgenticRole` carries the role; tool calls/results are content blocks, so there is no separate `ToolName` on `kernel.Event`.
- The budget is a soft cap between calls; it is not a request timeout.
- Context usage is an estimate (`JSON bytes / 4` by default), not the provider tokenizer; dynamic prompts/compaction are threshold hints and can occasionally fire early/late. The compact flow assumes the model honors the forced `compact_context(handoff)` instruction at the hard threshold.
- `compact_context` is internal by default via `eino.loop.internal_tools`; if you change `eino.compact.tool_name`, add that name to `internal_tools` so the internal tool events stay hidden.
- HITL is blocking and in-process; it is not durable across restarts. Approval prompts must never be replaced by `ask_user_question`; the approval middleware is the only grant path.
- `agent.Definition` covers built-in middleware; custom middleware/subagent orchestration still needs Go code. `Registry` is in-memory (no distributed registry/cache), and `RuntimeHost` currently loads definitions at startup; use `Registry.Load` from business code for DB refresh.
- `session.JSONLStore` is single-process only (no cross-process lock or file locking). A crash can leave a partial trailing line; `LoadEvents` reports malformed lines with their line number for inspection/truncation. The session plugin implements only message / messages_replaced events, not upstream rollback, branching or other event kinds.
- The middleware runs after initialization only; wrap models that are safe to substitute. Do not use it to change the `model.AgenticModel` interface.

## Development

```bash
go test ./... -count=1
go vet ./...
```

All tests use `httptest` and local stub models; no network or API keys are required.

## License

Apache License 2.0, see [LICENSE](LICENSE).
