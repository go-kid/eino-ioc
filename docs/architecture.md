# Architecture

v0.2 direction: **eino-ioc is a pluginized assembly shell around Eino agents.**

- **Eino / eino-ext own the agent.** ADK Runner, agent loops (chat, ReAct, DeepAgent, ...),
  agentic/tool-calling models, tools and middleware stay there. We do not
  reimplement them.
- **eino-ioc owns the build.** It plugs in *channels* (ingress adapters) and the
  *runtime* contract, and makes everything around them replaceable — sessions,
  context compaction, logging, tracing, budget guard, ...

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
                          adk.Runner -> ChatModelAgent / tools / models
                                        │
                                kernel.Event (standard)
                                        │
           channel adapts the standard response back to its own protocol
```

The two contract halves live in `github.com/go-kid/eino-ioc/kernel`:

| Object | Meaning |
|---|---|
| `kernel.Request` | `ID`, `SessionID`, `Messages []*schema.Message`, `Stream`, `Metadata` |
| `kernel.Event` | `Type` (`message` / `done`), `AgentName`, `Role`, `ToolName`, `Message`, `Usage`, `Data` |
| `kernel.Runtime` | `Run(ctx, *Request, EmitFunc) error` |
| `kernel.Channel` | `Name() string` + `Serve(ctx, Runtime) error` |
| `kernel.RuntimePlugin` | `Wrap(next Runtime) Runtime`; `kernel.Chain(base, plugins...)` makes the first plugin outermost |
| `kernel.SessionStore` | `Load/Save` — replaceable session storage seam |
| `kernel.Compactor` | `Compact(ctx, messages)` — replaceable context compaction seam |
| `kernel.Observer` | `OnRunStart` / `OnEvent` / `OnRunEnd` — logging, tracing, metrics seam |

Only `kernel` is imported by channel adapters. It depends on Eino only for
`schema.Message` / `schema.TokenUsage` — the standard object, not any protocol.
`adkruntime` is the Eino ADK adapter (implementation of `kernel.Runtime`).

## Request flow

1. A **Channel** parses its own wire format (HTTP JSON, WeChat XML, a packet,
   ...) and builds a `kernel.Request`. Channel-specific details go to `Metadata`.
2. Optional **runtime plugins** run around `Runtime.Run`: load session → compact
   context → inject trace/observer → budget guard → ...
3. `adkruntime.Runtime.Run` calls `adk.Runner.Run(ctx, req.Messages)` and maps
   every ADK `MessageOutput` to a `kernel.Event`:
   - complete message or stream chunk → `Event{Type: EventMessage, Role, AgentName, ToolName, Message}`
   - last reported `ResponseMeta.Usage` → carried on the final `Event{Type: EventDone, Usage}`
   - ADK errors are returned from `Run` (channels map them to their error format).
4. The Channel serializes the standard events back to its protocol (SSE, JSON,
   WeChat reply, ...).

## Plugins — DSH-style "everything is a plugin"

There is no single `Plugin` interface. Instead there are narrow seams, and
ioc's **interface-slice injection** turns them into a registry:
`[]kernel.Observer `wire:""`` receives every observer component, `[]kernel.RuntimePlugin` every runtime decorator, etc.
A user can therefore add, remove or replace a plugin without touching the
runtime or a channel.

| Concern | Seam | Where it plugs in | Built today |
|---|---|---|---|
| Ingress protocols | `kernel.Channel` | outside the runtime | interface only |
| Session state | `kernel.SessionStore` | runtime plugin | interface only |
| Context compaction | `kernel.Compactor` | before `Runtime.Run` / runtime plugin | interface only |
| Logs / traces / metrics | `kernel.Observer` | runtime plugin or ADK middleware | interface only |
| Model call policy | `einoioc.ModelMiddleware` (`ModelPostProcessor`) | ioc post-processor around `model.BaseChatModel` | ✅ `CountingModel`, `TokenBudget` |
| Tools / ADK middleware | Eino `tool.BaseTool` / `adk.ChatModelAgentMiddleware` | `[]tool.BaseTool `wire:""`` and ADK config | slice-injection pattern (agent example) |
| Agent execution | `kernel.Runtime` | Eino ADK adapter | ✅ `adkruntime` (messages, stream chunks, usage, errors) |

Planned plugin seams are intentionally small interfaces, not a framework.
When the interface is not enough (e.g. an HTTP channel that must register
handlers rather than own a server), add an optional interface in the channel's
own package — do not grow `kernel`.

### Wiring sketch

```go
type Server struct {
	Channels []kernel.Channel       `wire:""`
	Runtime  kernel.Runtime         `wire:""`   // *adkruntime.Runtime
	Plugins  []kernel.RuntimePlugin `wire:""`   // sessions, compaction, tracing...
	Observers []kernel.Observer     `wire:""`
}

func (s *Server) AfterPropertiesSet(ctx context.Context) error {
	s.Runtime = kernel.Chain(s.Runtime, s.Plugins...)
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
| `kernel` | `Request`, `Event`, `Runtime`, `Channel`, `RuntimePlugin`, `Chain`, `SessionStore`, `Compactor`, `Observer` |
| `adkruntime` | `New(ctx, &Config{Agent, EnableStreaming})`, `FromRunner`, `Run` mapping ADK `AgentEvent` → `kernel.Event`; tests with a real `adk.ChatModelAgent` + stub model |
| `ioc/ext/effect` (promoted to ioc) | Cordis-style reversible scope: `Add`/`AddE` return an idempotent disposer; `Close`/`CloseWithContext` run cleanups LIFO. Embed `*effect.Scope` in an ioc component and ioc calls `CloseWithContext` automatically at app close. Add-after-close runs immediately. |
| `ioc/ext/events` (promoted to ioc) | Typed dispatchers: `Event[T]` (sequential/parallel emit), `Waterfall[T]` (middleware chain, `Prepend`, short-circuit), `Bail[T,R]` (first stop wins), `Serial[T,R]` (last result). All registrations return disposers. A dispatcher instance is itself an ioc component injectable by its concrete type. |
| `ioc/ext/assembly` (promoted to ioc) | DSH-style bundle/profile/patch layering: `Bundle` → `Profile` → `Resolve`; ops `insert/update/replace/remove/enable/disable`; YAML `ParseBundle`/`ParsePatch`; deep config merge; `Build(ctx, lines, factories)` calls a factory per enabled line and returns `[]any` for `app.SetComponents`. Duplicate ids and bad anchors are errors. Disabled lines stay in the tree (visible, explicit) but are not built. |
| root `einoioc` | `ChatModelComponent`, `QualifiedModel`, `ModelPostProcessor`, `CountingModel`, `TokenBudget` / `BudgetModel` |

Tests: `go test ./... -count=1` covers kernel plugin ordering, ADK message
mapping, ADK streaming chunks, usage forwarding, empty-request rejection,
kernel/adkruntime cases here; effect/events/assembly cases live in the ioc repo.

## Non-goals for now

- No reimplementation of agent loops, tool-calling loops, model adapters,
  checkpointing: that is Eino/eino-ext.
- No concrete HTTP/WeChat/DingTalk channel yet. The channel contract is ready so
  these can be separate packages/plugins.
- No default session/compaction/observer implementations yet.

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

Promoted to ioc: `effect`, `events`, `assembly` now live in `github.com/go-kid/ioc/ext/...`.

## Rules of thumb

- `kernel` types must stay protocol-agnostic and runtime-agnostic.
- Channels translate only. They do not call models or implement loops.
- Agent behavior changes belong in Eino middleware / tools, not `kernel`.
- If the same concern appears in two channels, it belongs in a runtime plugin or
  kernel seam, not in either channel.
