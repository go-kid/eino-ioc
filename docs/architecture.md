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
| `kernel.Event` | `Type` (`message` / `done`), `AgentName`, `Role` (`schema.AgenticRoleType`), `Message *schema.AgenticMessage`, `Usage`, `StreamID` (groups streaming chunks), `Data` |
| `kernel.Runtime` | `Run(ctx, *Request, EmitFunc) error` |
| `kernel.Loop` | `Name() string` + `Build(ctx) (Runtime, error)` — build-time agent-loop plugin seam |
| `kernel.Channel` | `Name() string` + `Serve(ctx, Runtime) error` |
| `kernel.RuntimePlugin` | `Wrap(next Runtime) Runtime`; `kernel.Chain(base, plugins...)` makes the first plugin outermost |
| `kernel.SessionEventStore` (`SessionStore` alias) | `LoadEvents` / `AppendEvents` — append-only event log; `SessionEvent`, `LoadSessionEventsRequest/Result` mirror Eino ADK 0.10 alpha |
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
| Session state | `kernel.SessionEventStore` | runtime plugin (`session.Plugin`) | ✅ `session.JSONLStore` / `session.InMemoryStore`, replay, optional compaction, streaming aggregation |
| Context compaction | `kernel.Compactor` | before `Runtime.Run` / runtime plugin | interface only |
| Logs / traces / metrics | `kernel.Observer` | runtime plugin (`observer.Plugin`) | ✅ hook wiring; no built-in sink yet |
| Agent loop | `kernel.Loop` | build time: constructs the Runtime | ✅ `loop/adkchat` (ChatModelAgent: chat / ReAct) |
| Model call policy | `einoioc.ModelMiddleware` (`ModelPostProcessor`) | ioc post-processor around `model.AgenticModel` | ✅ `CountingModel`, `TokenBudget` |
| Tools / ADK middleware | Eino `tool.BaseTool` / typed ADK middleware | `[]tool.BaseTool` and `adkchat.Loop.Handlers []adk.TypedChatModelAgentMiddleware[*schema.AgenticMessage]` | slice-injection; built-in `skill.Component` |
| Skills / instructions | Eino `adk/middlewares/skill` + `skill.Backend` | `skill.Component` → `adkchat.Loop.Handlers` | ✅ `DirBackend` + `Component` |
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
	Plugins  []kernel.RuntimePlugin `wire:""`   // observer.Plugin, session.Plugin, ...
	Runtime  kernel.Runtime
}

func (s *Server) AfterPropertiesSet(ctx context.Context) error {
	rt, err := s.Loop.Build(ctx)
	if err != nil {
		return err
	}
	s.Runtime = kernel.Chain(rt, s.Plugins...)
	for _, ch := range s.Channels {
		go ch.Serve(ctx, s.Runtime) // lifecycle owner TBD (Runner/Closer)
	}
	return nil
}
```

## Consumption layers

`kernel.Event` is the core stream. Two opt-in layers sit on top of it:

| Layer | Package | Use it when |
|---|---|---|
| Raw event stream | `kernel.Event` | you need full fidelity or custom logic |
| Typed stream + result | `stream` | you want text / reasoning / tool call / tool result / done events and an accumulated result |
| Callback facade | `callback` | you want a quick prototype: fill in optional handlers such as `OnStreamingText` |

- `stream.Normalize(kernel.Event)` converts one raw event into typed `stream.Event` values;
  `stream.Run(ctx, rt, req, onEvent)` runs the runtime, invokes `onEvent`, and returns a
  `stream.Result` (`Text`, `Reasoning`, `ToolCalls`, `ToolResults`, `Messages`, `Usage`).
- `callback.Run(ctx, rt, req, callback.Handlers{...})` dispatches the typed events to
  optional `OnStart`, `OnStreamingText`, `OnReasoning`, `OnToolCall`, `OnToolResult` and
  `OnDone` functions and returns the same `stream.Result`. Nil handlers are skipped; an
  error returned by a handler stops the run.
- `stream.Event.Raw` always carries the original `kernel.Event`; the raw layer remains the
  source of truth.

`observer.Plugin` is the fixed-point observer wiring: add it to the runtime plugin chain and
it calls every injected `kernel.Observer` at `OnRunStart`, `OnEvent` and `OnRunEnd`. Observers
are read-only taps for logs/traces/metrics; they do not rewrite requests or write responses.

## Session loading (Eino 0.10 alpha-shaped)

The session contract follows Eino ADK's unreleased 0.10 work (inspected at
`v0.10.0-alpha.35`): an append-only event log plus replay. `kernel` defines
`SessionEvent`, `SessionEventKind` (`message`, `messages_replaced`),
`LoadSessionEventsRequest` (`After` / `Limit` / `Reverse` / `Kinds`),
`LoadSessionEventsResult`, and `SessionEventStore` (`LoadEvents` / `AppendEvents`).
The generic parameter is dropped because eino-ioc only persists
`*schema.AgenticMessage`.

- `session.JSONLStore` is the file store plugin: one append-only
  `<dir>/<hex(sessionID)>.jsonl` per session, one `SessionEvent` per line,
  `O_APPEND` + `fsync`, existing lines never rewritten (single-process).
  `session.InMemoryStore` is the zero-value test store; `FileStore` / `NewFileStore`
  are aliases for the JSONL store.
- Any database/object-store adapter only implements `kernel.SessionEventStore`
  (`LoadEvents` / `AppendEvents`) and is passed to `session.Plugin.Store`;
  `session.SelectEvents` reuses `After` / `Limit` / `Reverse` / `Kinds` semantics.
- `session.ReplayMessages` applies message and replacement events;
  `session.LoadMessages` follows `Next` pages.
- `session.Plugin` is a `kernel.RuntimePlugin`: it loads `req.SessionID` history,
  prepends it to `req.Messages`, optionally calls `Compactor`, runs the runtime,
  and appends this turn's input/output events after success. Runs for one
  session are serialized in-process. It is a pass-through when `Store` is nil
  or `SessionID` is empty.
- When Eino 0.10 is released, replace `session.Plugin` with the runner's native
  session support and keep the store contract close; the event names and load
  request shape intentionally mirror upstream.

## Skills

Eino's official `adk/middlewares/skill` owns the Skills System instruction,
the skill tool and inline/fork execution. eino-ioc adds the plugin wiring:

- `skill.DirBackend` implements Eino's `skill.Backend` (`List` / `Get`) by
  reading immediate `<dir>/<skill>/SKILL.md` subdirectories (YAML frontmatter +
  markdown body). Multiple dirs are merged; duplicate / nameless / malformed
  skills are errors. It reads files directly, avoiding the eino-ext local
  filesystem backend dependency.
- `skill.RemoteBackend` is another `skill.Backend`: `GET <BaseURL><ListPath>`
  (default `/skills`) accepts `[...]` or `{"skills":[...]}` frontmatter objects;
  `GET <BaseURL><GetPath>` (default `/skills/{name}`, URL-escaped) returns a flat
  skill object with `content` and optional `base_directory`. `Headers` carries
  auth, `HTTPClient` is configurable, non-2xx is an error. A central prompt
  repository with another wire format can implement `skill.Backend` directly.
- `skill.Component` embeds `adk.TypedChatModelAgentMiddleware[*schema.AgenticMessage]`.
  Its `AfterPropertiesSet` builds `skill.NewTyped` from an injected
  `skill.Backend` (precedence) or `eino.skill.dirs` (`DirBackend`); optional
  `AgentHub` / `ModelHub` support fork modes.
- `adkchat.Loop.Handlers` is an optional typed middleware slice passed to
  `TypedChatModelAgentConfig.Handlers`; ioc injects `[]skill.Component` there.
  This is a general Eino middleware seam, not skill-specific.

## What is implemented (v0.2 scaffold)

The generic `effect`, `events` and `assembly` packages were promoted into go-kid/ioc and removed from this module. Import them from `github.com/go-kid/ioc/ext/...`; ioc is pinned to `v1.6.5-0.20261218161138-bff29b77312b`. Their tests now live in the ioc repository.

| Package | Contents |
|---|---|
| `kernel` | `Request`, `Event` (with `StreamID`), `Runtime`, `Loop`, `Channel`, `RuntimePlugin`, `Chain`, `SessionEventStore`, `Compactor`, `Observer` |
| `adkruntime` | typed ADK adapter: `New(ctx, &Config{Agent adk.TypedAgent[*schema.AgenticMessage], EnableStreaming})`, `FromRunner(*adk.TypedRunner[*schema.AgenticMessage])`, `Run` mapping typed `AgentEvent` → `kernel.Event`; tests with a real typed `adk.NewTypedChatModelAgent` + stub AgenticModel |
| `loop/adkchat` | built-in `kernel.Loop` plugin: `Loop{Model model.AgenticModel, Tools []tool.BaseTool, Handlers []adk.TypedChatModelAgentMiddleware[*schema.AgenticMessage], Config *Config}` with config prefix `eino.loop`; `Build` creates a typed ChatModelAgent (chat or ReAct) and returns an `adkruntime.Runtime`; `PluginName = "adk-chat"` |
| `skill` | Eino official skill middleware integration: `DirBackend` scans local `<dir>/*/SKILL.md`; `RemoteBackend` adapts an HTTP central prompt repository (JSON list/get, headers/auth, `ListPath`/`GetPath`); `Component` implements typed `adk.TypedChatModelAgentMiddleware[*schema.AgenticMessage]` using an injected `skill.Backend` or `eino.skill.dirs`; optional `AgentHub` / `ModelHub`; `NewTyped` remains Eino's implementation |
| `stream` | typed layer: `Normalize(kernel.Event) []stream.Event`; `stream.Run` returns `*stream.Result` with `Text`, `Reasoning`, `ToolCalls`, `ToolResults`, `Messages`, `Usage`; kinds: text / reasoning / tool_call / tool_result / done |
| `callback` | callback facade: `callback.Run(ctx, rt, req, callback.Handlers{OnStart, OnStreamingText, OnReasoning, OnToolCall, OnToolResult, OnDone}) (*stream.Result, error)`; nil handlers skipped; handler errors stop the run |
| `observer` | `observer.Plugin` implements `kernel.RuntimePlugin`; calls `kernel.Observer` hooks at OnRunStart / OnEvent / OnRunEnd; read-only tap |
| `session` | `SessionEventStore` contract implementation: `JSONLStore` (append-only JSONL file plugin), `InMemoryStore`, `SelectEvents`, `ReplayMessages`, `LoadMessages`, `Plugin` (load history → optional `Compactor` → run → append input/output events; streaming chunks aggregated via `Event.StreamID` + `schema.ConcatAgenticMessages`) |
| `ioc/ext/effect` (promoted to ioc) | Cordis-style reversible scope: `Add`/`AddE` return an idempotent disposer; `Close`/`CloseWithContext` run cleanups LIFO. Embed `*effect.Scope` and ioc closes it with the app. |
| `ioc/ext/events` (promoted to ioc) | Typed dispatchers: `Event[T]`, `Waterfall[T]`, `Bail[T,R]`, `Serial[T,R]`; registrations return disposers. |
| `ioc/ext/assembly` (promoted to ioc) | `Bundle` → `Profile` → `Patch` layering; YAML `ParseBundle`/`ParsePatch`; `Build(ctx, lines, factories)` → `[]any` for `app.SetComponents`. |
| root `einoioc` | agentic-only model helpers: `ChatModelComponent` (eino-ext `agenticopenai` Chat Completions), `QualifiedModel`, `ModelPostProcessor`, `CountingModel`, `TokenBudget` / `BudgetModel` |

Tests: `go test ./... -count=1` covers kernel plugin ordering, typed ADK agentic
message mapping, agentic streaming chunks, usage forwarding, empty-request
rejection, adkchat loop plugin injection/Build, stream normalization/aggregation,
callback dispatch/error stop, observer plugin hooks, session replay, stores,
history load/save, streaming aggregation, compaction and ioc wiring, skill
backend parsing, RemoteBackend HTTP list/get/auth, and skill middleware
prompt/tool injection via adkchat;
effect/events/assembly cases live in the ioc repo.

## Non-goals for now

- No reimplementation of agent loops, tool-calling loops, model adapters,
  checkpointing: that is Eino/eino-ext.
- No concrete HTTP/WeChat/DingTalk channel yet. The channel contract is ready so
  these can be separate packages/plugins.
- No `Compactor` implementation or observer sink yet; `session` has built-in in-memory and single-process file stores only (no database / multi-process backend).
- No classic `*schema.Message` / `model.BaseChatModel` compatibility; the model path is agentic-only.

## v0.2 roadmap (remaining)

1. `channel/http`: protocol adapters for OpenAI `/chat/completions`,
   `/responses`, Anthropic `/messages` and a custom endpoint; SSE pass-through
   from `kernel.Event`.
2. `Compactor` implementation (for example token-threshold compaction) and
   additional durable session backends; session loading and the event-store
   subset already live in `session`.
3. Observer sinks: `slog` + OpenTelemetry-compatible spans (the `observer.Plugin` wiring exists).
4. Channel adapters for WeChat Work / DingTalk.
5. Channel lifecycle: start/stop as ioc `ApplicationRunnerWithContext` /
   `CloserComponentWithContext` components.

Done in this pass: agentic-only model layer (`model.AgenticModel` / `*schema.AgenticMessage`, eino-ext `agenticopenai`), typed ADK runner, loop plugin seam `kernel.Loop` + built-in `loop/adkchat`, typed `stream` layer, `callback` facade, `observer.Plugin` hook wiring, Eino 0.10-alpha-shaped session loading (`session` package), built-in skill middleware wiring (`skill` package + `adkchat.Loop.Handlers`), and the HTTP `skill.RemoteBackend`.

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
- The raw `kernel.Event` stream stays the source of truth; `stream` and `callback`
  are opt-in convenience layers, not replacements.
- Observers are read-only taps; renderers/transport writers belong in a channel or
  a callback handler.
- Streaming chunks should carry `kernel.Event.StreamID`; `session.Plugin` relies on
  it to aggregate chunks into one persisted message.
- Session events are append-only: append `message` events for a new turn or one
  `messages_replaced` event after compaction; never rewrite old events.
- Keep `session.Plugin` isolated: when Eino 0.10's runner session support is
  available, replace the plugin and keep the store contract.
- Skills stay Eino-official: `skill.Component` only builds `adk/middlewares/skill`
  middleware; `DirBackend` and `RemoteBackend` are two `skill.Backend` adapters,
  and any other backend (database, object store, custom HTTP API) is injected
  through `Component.Backend` without touching the loop or middleware.
- Storage backends are only adapters over `kernel.SessionEventStore`; JSONL is the
  reference file plugin, a database store should not change session.Plugin.
