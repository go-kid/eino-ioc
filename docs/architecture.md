# Architecture

v0.2 direction: **eino-ioc is a pluginized assembly shell around Eino agents.**

- **Eino / eino-ext own the agent.** ADK Runner, agent loops (chat, ReAct, DeepAgent, ...),
  agentic/tool-calling models, tools and middleware stay there. We do not
  reimplement them.
- **eino-ioc owns the build.** It plugs in *channels* (ingress adapters) and the
  *runtime* contract, and makes everything around them replaceable — sessions,
  context compaction, logging, tracing, budget guard, ...

- **The model and loop contracts are agentic-first.** Model calls use `model.AgenticModel` / `*schema.AgenticMessage` (eino-ext `agenticopenai`); loops are build-time `kernel.Loop` plugins, with `loop/adkchat` as the built-in ADK ChatModelAgent implementation. The old `*schema.Message` / `model.BaseChatModel` path is intentionally unsupported.

## Layers

```
           ┌────────────────────── channel plugins ──────────────────────┐
 ingress → │ HTTP /chat /responses /messages · WeChat · DingTalk · pkt  │
           └────────────────────────────┬───────────────────────────────┘
                               kernel.Request (standard)
                                        │
                       ┌────────────────▼────────────────┐
                       │      runtime plugin chain        │
                       │ sessions · compaction · observe  │
                       └────────────────┬────────────────┘
                                        │ kernel.Runtime
                          Eino ADK Runtime (adkruntime)
                          adk.TypedRunner[*schema.AgenticMessage] -> TypedChatModelAgent
                                        │
                                kernel.Event (standard)
                                        │
           channel adapts the standard response back to its own protocol
```

The contracts live in `github.com/go-kid/eino-ioc/kernel`:

| Object | Meaning |
|---|---|
| `kernel.Request` | `ID`, `SessionID`, `Messages []*schema.AgenticMessage`, `Stream`, `Metadata` |
| `kernel.Event` | `Type` (`message` / `done`), `AgentName`, `Role` (`schema.AgenticRoleType`), `Message *schema.AgenticMessage`, `Usage`, `Data` |
| `kernel.Runtime` | `Run(ctx, *Request, EmitFunc) error` |
| `kernel.Loop` | `Name() string` + `Build(ctx) (Runtime, error)` — build-time agent-loop plugin seam |
| `kernel.Channel` | `Name() string` + `Serve(ctx, Runtime) error` |
| `kernel.RuntimePlugin` | `Wrap(next Runtime) Runtime`; `kernel.Chain(base, plugins...)` makes the first plugin outermost |
| `kernel.SessionStore` | `Load/Save` — replaceable session storage seam |
| `kernel.Compactor` | `Compact(ctx, messages)` — replaceable context compaction seam |
| `kernel.Observer` | `OnRunStart` / `OnEvent` / `OnRunEnd` — logging, tracing, metrics seam |

Only `kernel` is imported by channel adapters. It depends on Eino only for
`schema.AgenticMessage` / `schema.AgenticRoleType` / `schema.TokenUsage` — the
standard object, not any protocol. `adkruntime` is the Eino ADK adapter
(implementation of `kernel.Runtime` over typed
`adk.TypedRunner[*schema.AgenticMessage]`). `loop/adkchat` is the built-in
`kernel.Loop` implementation.

## Request flow

1. A **Channel** parses its own wire format (HTTP JSON, WeChat XML, a packet,
   ...) and builds a `kernel.Request`. Channel-specific details go to `Metadata`.
2. Before serving, a **loop plugin** implementing `kernel.Loop` builds the
   runtime. `loop/adkchat.Loop.Build` creates a typed `adk.TypedChatModelAgent`
   from the injected `model.AgenticModel`, tools and `eino.loop` config: without
   tools it is a chat loop, with tools it runs the ADK ReAct loop.
3. Optional **runtime plugins** run around `Runtime.Run`: load session → compact
   context → inject trace/observer → budget guard → ...
4. `adkruntime.Runtime.Run` calls `TypedRunner.Run(ctx, req.Messages)` and maps
   every ADK `MessageOutput` to a `kernel.Event`:
   - complete `*schema.AgenticMessage` or stream chunk →
     `Event{Type: EventMessage, Role: AgenticRole, AgentName, Message}`
   - tool calls/results stay in `Message.ContentBlocks`
   - last reported `ResponseMeta.TokenUsage` → carried on the final
     `Event{Type: EventDone, Usage}`
   - ADK errors are returned from `Run` (channels map them to their error format).
5. The Channel serializes the standard events back to its protocol (SSE, JSON,
   WeChat reply, ...).

## Plugins — DSH-style "everything is a plugin"

There is no single `Plugin` interface. Instead there are narrow seams, and
ioc's **interface-slice injection** turns them into a registry:
`[]kernel.Observer` (with `wire:""`) receives every observer component, `[]kernel.RuntimePlugin` every runtime decorator, etc.
A user can therefore add, remove or replace a plugin without touching the
runtime or a channel.

| Concern | Seam | Where it plugs in | Built today |
|---|---|---|---|
| Ingress protocols | `kernel.Channel` | outside the runtime | interface only |
| Session state | `kernel.SessionStore` | runtime plugin | interface only |
| Context compaction | `kernel.Compactor` | before `Runtime.Run` / runtime plugin | interface only |
| Logs / traces / metrics | `kernel.Observer` | runtime plugin or ADK middleware | interface only |
| Agent loop | `kernel.Loop` | build time: constructs the Runtime | ✅ `loop/adkchat` (ChatModelAgent: chat / ReAct) |
| Model call policy | `einoioc.ModelMiddleware` (`ModelPostProcessor`) | ioc post-processor around `model.AgenticModel` | ✅ `CountingModel`, `TokenBudget` |
| Tools / ADK middleware | Eino `tool.BaseTool` / typed ADK middleware | `[]tool.BaseTool` (with optional wire tag) and typed ADK config | slice-injection pattern (agent example) |
| Agent execution | `kernel.Runtime` | Eino ADK typed adapter | ✅ `adkruntime` (agentic messages, stream chunks, usage, errors) |


Planned plugin seams are intentionally small interfaces, not a framework.
When the interface is not enough (e.g. an HTTP channel that must register
handlers rather than own a server), add an optional interface in the channel's
own package — do not grow `kernel`.

### Wiring sketch

```go
type Server struct {
	Channels []kernel.Channel       `wire:""`
	Loop     kernel.Loop            `wire:""`   // *adkchat.Loop (chat / ReAct)
	Plugins  []kernel.RuntimePlugin `wire:""`   // sessions, compaction, tracing...
	Observers []kernel.Observer     `wire:""`
	Runtime  kernel.Runtime
}

func (s *Server) AfterPropertiesSet(ctx context.Context) error {
	rt, err := s.Loop.Build(ctx)
	if err != nil {
		return err
	}
	s.Runtime = kernel.Chain(rt, s.Plugins...)
	// optionally wrap Runtime with an observer plugin reading s.Observers
	...
	for _, ch := range s.Channels {
		go ch.Serve(ctx, s.Runtime) // lifecycle owner TBD (Runner/Closer)
	}
	return nil
}
```

## What is implemented (v0.2 scaffold)

The generic `effect`, `events` and `assembly` packages were promoted into go-kid/ioc and removed from this module. Import them from `github.com/go-kid/ioc/ext/...`; ioc is pinned to `v1.6.5-0.20261218161138-bff29b77312b`. Their tests now live in the ioc repository.

| Package | Contents |
|---|---|
| `kernel` | `Request`, `Event`, `Runtime`, `Loop`, `Channel`, `RuntimePlugin`, `Chain`, `SessionStore`, `Compactor`, `Observer` |
| `adkruntime` | typed ADK adapter: `New(ctx, &Config{Agent adk.TypedAgent[*schema.AgenticMessage], EnableStreaming})`, `FromRunner(*adk.TypedRunner[*schema.AgenticMessage])`, `Run` mapping typed `AgentEvent` → `kernel.Event`; tests with a real typed `adk.NewTypedChatModelAgent` + stub AgenticModel |
| `loop/adkchat` | built-in `kernel.Loop` plugin: `Loop{Model model.AgenticModel, Tools []tool.BaseTool, Config *Config}` with config prefix `eino.loop`; `Build` creates a typed ChatModelAgent (chat or ReAct) and returns an `adkruntime.Runtime`; `PluginName = "adk-chat"` |
| `ioc/ext/effect` (promoted to ioc) | Cordis-style reversible scope: `Add`/`AddE` return an idempotent disposer; `Close`/`CloseWithContext` run cleanups LIFO. Embed `*effect.Scope` and ioc closes it with the app. |
| `ioc/ext/events` (promoted to ioc) | Typed dispatchers: `Event[T]`, `Waterfall[T]`, `Bail[T,R]`, `Serial[T,R]`; registrations return disposers. |
| `ioc/ext/assembly` (promoted to ioc) | `Bundle` → `Profile` → `Patch` layering; YAML `ParseBundle`/`ParsePatch`; `Build(ctx, lines, factories)` → `[]any` for `app.SetComponents`. |
| root `einoioc` | agentic-only model helpers: `ChatModelComponent` (eino-ext `agenticopenai` Chat Completions), `QualifiedModel`, `ModelPostProcessor`, `CountingModel`, `TokenBudget` / `BudgetModel` |

Tests: `go test ./... -count=1` covers kernel plugin ordering, typed ADK agentic
message mapping, agentic streaming chunks, usage forwarding, empty-request
rejection and adkchat loop plugin injection/Build; effect/events/assembly cases
live in the ioc repo.

## Non-goals for now

- No reimplementation of agent loops, tool-calling loops, model adapters,
  checkpointing: that is Eino/eino-ext.
- No concrete HTTP/WeChat/DingTalk channel yet. The channel contract is ready so
  these can be separate packages/plugins.
- No default session/compaction/observer implementations yet.
- No classic `*schema.Message` / `model.BaseChatModel` compatibility; the model path is agentic-only.

## v0.2 roadmap (remaining)

1. `channel/http`: protocol adapters for OpenAI `/chat/completions`,
   `/responses`, Anthropic `/messages` and a custom endpoint; SSE pass-through
   from `kernel.Event`.
2. `plugin/session` in-memory `SessionStore` + append/save semantics;
   `plugin/compact` token-threshold compactor (with `einoioc.TokenBudget` for
   guardrails).
3. Observer plugin: `slog` + OpenTelemetry-compatible spans.
4. Channel adapters for WeChat Work / DingTalk.
5. Channel lifecycle: start/stop as ioc `ApplicationRunnerWithContext` /
   `CloserComponentWithContext` components.

Done in this pass: agentic-only model layer (`model.AgenticModel` / `*schema.AgenticMessage`, eino-ext `agenticopenai`), typed ADK runner, loop plugin seam `kernel.Loop` + built-in `loop/adkchat`.

Promoted to ioc: `effect`, `events`, `assembly` now live in `github.com/go-kid/ioc/ext/...`.

## Rules of thumb

- `kernel` types must stay protocol-agnostic and runtime-agnostic.
- Channels translate only. They do not call models or implement loops.
- Agent behavior changes belong in Eino middleware / tools, not `kernel`.
- If the same concern appears in two channels, it belongs in a runtime plugin or
  kernel seam, not in either channel.
- Request/Event messages are agentic-only (`*schema.AgenticMessage`); do not
  reintroduce the classic `*schema.Message` path.
- Loop selection is a build-time `kernel.Loop` plugin; Runtime decoration is
  `kernel.RuntimePlugin`.
- Loop plugins build a runtime; channels and runtime plugins never construct
  models or loops directly.
