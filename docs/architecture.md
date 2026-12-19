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
| `kernel.Event` | `Type` (`message` / `done`), `AgentName`, `Role` (`schema.AgenticRoleType`), `Message *schema.AgenticMessage`, `Usage`, `StreamID` (groups streaming chunks), `Internal` (framework-internal traffic hidden by stream/callback), `Data` |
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

## Prompt layering and context compaction

Prompt placement is deliberate: stable content belongs at the start (cheap for prefix
caching), volatile content belongs at the tail and must never enter state/history.
For the same reason `compact_context` is registered once in `BeforeAgent` and stays in
the tool list from the first call: adding/removing a tool at 70% would change the
prompt/tools prefix exactly when a large history makes KV-cache reuse most valuable.
Only the hidden tail notice changes at the thresholds.

| Layer | Component | Hook | Persistence / cache effect |
|---|---|---|---|
| Stable prompt | `prompt.Static` | `BeforeAgent` → `runCtx.Instruction` | part of the system instruction; stable prefix |
| Dynamic prompt | `prompt.Dynamic` | `WrapModel` appends a `<dynamic_context>` message to a copy of the call input | tail-only; not in state or session; template data `Now` + contextmeter `Snapshot` |
| Compaction notices | `compact.Component` | `BeforeModelRewriteState` + `WrapModel` | ephemeral tail notices at 70%/90%; never persisted |

`compact_context(handoff)` is the single compaction entry point for both proactive
(model calls it after the 70% hint) and forced (90% hard notice) paths. The handoff
is the tool argument. After the tool result, before the **next model node in the same
ReAct loop**, `compact` swaps `state.Messages` to `[system prefix] + [compacted user
message]` and calls `session.ReplaceHistory` with the compacted conversation. The
compacted message contains the handoff and, by default (`include_user_messages`),
every user message verbatim; the original user messages are also stored in the
message `Extra` (`eino_ioc_user_messages`) so later compactions preserve them without
nesting previous compacted prompts. With `IncludeUserMessages=false` the model-visible
message contains only the handoff, while the audit report still carries the transcript.

`session.Plugin` drains pending replacement requests at each emitted event, appends a
`messages_replaced` session event, resets its output collector so pre-compaction
outputs are not persisted, and ignores all `Event.Internal` messages. The latter is
essential because Eino may emit a compact tool result after the next model call has
already started, so ordering alone is not a reliable filter. The final
answer generated after compaction is persisted after the replacement. Without a
session plugin, state is still replaced for the remainder of the current ReAct loop,
but there is no cross-run persistence.

`compact.Auditor` is the audit seam: it receives a `Report` with trigger, handoff,
verbatim user transcript, window/used tokens, percent and replaced-message count;
`SessionID` is filled from `session.SessionIDFromContext`. Handoff is user-invisible by
default: `adkruntime` marks tool call/result events for `InternalTools` (default
`compact_context`) as `Event.Internal`; `stream`/`callback` skip them while raw events
and `kernel.Observer` still see them for trace. If `compact.tool_name` changes, add it
to `eino.loop.internal_tools`. The threshold behavior depends on the model following
the hard notice; the default estimator is heuristic (`JSON bytes / 4`), not a provider
tokenizer.

## Human-in-the-loop: questions and forced tool approval

HITL follows DSH 0.3.0-rc.4's two-seam split and stays blocking in this first
version: the tool call waits for an answerer, then the same ReAct loop continues.
No Eino checkpoint/interrupt resume is involved yet.

- **Model questions** — `askuser.Component` registers `ask_user_question` once
  in `BeforeAgent`; it stays in the tool list for every call (stable prefix).
  Each question has `id`, `question`, optional `header`, `detail`, `multi_select`,
  and `options: [{label, description?, recommended?}]`. The recommendation is
  explicit: `recommended: true`, the recommended option must be first and at
  most one may be flagged; labels stay clean. The tool calls
  `hitl.Questions.Ask` (blocking) and returns `{"answers":[...]}` as an ordinary
  JSON tool result. Empty `selected` + no `custom` means skipped; the tool
  description says not to retry a skip or treat it as permission. With no
  answerer the tool returns a structured `no_user_answerer` error result.
- **Forced tool approval** — `approval.Component` is a typed middleware; it
  never changes the tool list. Configure `eino.approval.tools` plus optional
  per-tool `reasons`; `policy` is `ask` (default) or `never`. Before a matching
  tool body runs, the wrapper asks `hitl.Approvals.Request` using
  `ToolContext.Name` / `ToolContext.CallID` and the raw arguments. It wraps all
  four Eino call shapes (Invokable, Streamable, Enhanced Invokable, Enhanced
  Streamable). Only `allowed-once` calls the original endpoint; rejections,
  cancellation, missing answerers, answerer errors/panics and invalid outcomes
  fail closed. Non-grants return a normal JSON tool result carrying an
  `APPROVAL_REJECTED` / `APPROVAL_CANCELLED` / `APPROVAL_UNAVAILABLE` code, so
  the model can explain and continue. Grants are one-shot.
- **Answerer chain** — `channel/cli.Channel` is the first concrete responder: it
  renders questions/options and approval requests to the terminal, reads numbered
  answers/`y/N`, and implements both answerer interfaces. The runnable end-to-end
  demo [`examples/codeviewer`](../examples/codeviewer/README.md) wires MiniMax,
  tools, askuser, approval, session and this channel together (with captured live
  transcripts). Implement `hitl.QuestionAnswerer` and/or
  `hitl.ApprovalAnswerer` (`hitl.Responder` combines both). They can be ioc
  components collected into the service's `Answerers` slice, or attached to a
  run through `hitl.WithResponder` / `WithQuestionAnswerer` /
  `WithApprovalAnswerer` (for example by an HTTP channel that sends an
  interaction SSE frame and waits for the answer POST). Context answerers run
  first; returning `hitl.ErrNotHandled` delegates to the next. Approvals with
  no answerer become `unavailable`; questions return `hitl.ErrNoAnswerer`.
- **Audit/correlation** — services emit `question.asked`/`question.answered` and
  `approval.asked`/`approval.decided` records to `hitl.Auditor`s. Approval
  asked/decided pairs share a `RequestID`; records carry `SessionID`, `RunID`,
  `AgentID`, tool/call/reason/arguments and outcome. `adkruntime` attaches
  `kernel.RunInfo{RequestID, SessionID}` from `kernel.Request` so services fill
  identity automatically. Approval grants are never derived from
  `ask_user_question` answers; the middleware is the only authorization path.

Blocking is a deliberate first-phase choice (DSH itself blocks tool calls in its
question/approval seams). It keeps session commits natural and needs no new
kernel resume contract. The trade-off: a run goroutine/connection stays open
while waiting, a client disconnect cancels the request, and pending interactions
do not survive process restart. A durable/timed-pending phase would add Eino
`compose.Interrupt`/`StatefulInterrupt` + `Runner.ResumeWithParams` +
`CheckPointStore`, which requires a new `kernel.ResumableRuntime`/interrupt event
and coordination with `session.Plugin`; HITL request/outcome types can be reused.

## Runtime agent assembly: Definition -> Factory -> Registry/Router

The ioc graph is a startup-time single-agent path. SaaS/multi-tenant use needs
agents as data and multiple isolated runtimes. The assembly is layered so each
consumer chooses how much it wants:

```text
Definition (pure data, leaf package, no ioc imports)
        |
        v
Factory (pure Go builders + shared dependencies) --> kernel.Runtime
        ^                                  |
        |                                  v
ioc adapter / DB loader            Registry (agentID@version) -> Router (kernel.Runtime)
                                                   ^
                                                   |
                                                Channel (unchanged)
```

- `Definition` is JSON/YAML-friendly data: `ID`, optional `Version`, `Name`,
  `Description`, `Model *einoioc.ChatConfig`, `Instruction`, `MaxIterations`,
  `EnableStreaming`, `InternalTools`, ordered `Tools` allow-list, `ContextWindow`,
  `Prompt` (static/dynamic), `Skills`, `Compact`, `AskUser` bool, `Approval`,
  `Session` bool. No live objects/secrets.
- `Factory` has no ioc or YAML dependency. Explicit dependencies: `Tools`
  (`*agent.ToolRegistry`), `SessionStore`, `Observers`, `Questions`, `Approvals`,
  `CompactAuditors`, optional `ModelBuilder`. Build order: model -> resolve
  only named tools -> per-agent middleware in fixed order static prompt -> skill
  -> dynamic prompt -> compact -> askuser -> approval -> adkchat.Loop.Build ->
  optional session/observer plugins. A shared context meter is built per runtime
  from `ContextWindow` when dynamic prompt/compact is used.
- `ToolRegistry` registers by `Info().Name`; duplicate/unknown names error.
  This is the per-agent tool scoping boundary replacing ioc's global tool slice.
- `Registry` is in-memory. `Load(ctx, defs)` builds all runtimes before an atomic
  swap; failed loads keep the previous snapshot; in-flight runs keep their old
  runtime. Keys are `id` or `id@version`; `Resolve` latest, `ResolveVersion`
  exact. `IDs`, `Single` are helpers.
- `Router` implements `kernel.Runtime`. It resolves `Request.AgentID`; with
  exactly one registered agent an empty AgentID falls back to it. It sets
  `child.AgentID` and scopes SessionID to `agentID/sessionID` so agents can share
  one session store. `kernel.Request`/`RunInfo` add `AgentID`; HITL requests/audit
  records fill it from RunInfo. Channels do not change: multi-agent channels
  receive `Registry.Router()` as their Runtime.
- `agent/ioc.RuntimeHost` is the optional IOC adapter: `Config` binds
  `eino.agents.definitions`; fields collect shared `[]tool.BaseTool`,
  `SessionStore`, `Observers`, `Questions`, `Approvals`, `CompactAuditors`;
  `AfterPropertiesSet` creates the Factory/Registry, loads definitions and
  exposes `Registry` + `Runtime` (Router). It never builds models/middleware
  itself. For DB-driven runtime creation, business code calls `Factory`/
  `Registry` directly (or constructs `RuntimeHost` with a DB-loaded Config); ioc
  is optional.

The existing codeviewer example still uses direct ioc loop wiring (legacy
static path) and remains compatible. Not covered yet: custom middleware handler
specs beyond the built-ins, per-agent custom skill backends, subagent/DeepAgent
collaboration, distributed registry/cache, and persistent definition storage.
Registry/Router only handles multiple independent agents.

## What is implemented (v0.2 scaffold)

The generic `effect`, `events` and `assembly` packages were promoted into go-kid/ioc and removed from this module. Import them from `github.com/go-kid/ioc/ext/...`; ioc is pinned to `v1.6.5-0.20261218161138-bff29b77312b`. Their tests now live in the ioc repository.

| Package | Contents |
|---|---|
| `kernel` | `Request` (incl. optional `AgentID`), `Event` (with `StreamID` / `Internal`), `RunInfo` context helper (`RequestID`/`SessionID`/`AgentID`), `Runtime`, `Loop`, `Channel`, `RuntimePlugin`, `Chain`, `SessionEventStore`, `Compactor`, `Observer` |
| `adkruntime` | typed ADK adapter: `New(ctx, &Config{Agent adk.TypedAgent[*schema.AgenticMessage], EnableStreaming, InternalTools})`; injects `kernel.RunInfo{RequestID, SessionID}` into the run context; `FromRunner(*adk.TypedRunner[*schema.AgenticMessage])`, `Run` mapping typed `AgentEvent` → `kernel.Event`, marking tool call/result events for `InternalTools` as `Event.Internal`; tests with a real typed `adk.NewTypedChatModelAgent` + stub AgenticModel |
| `loop/adkchat` | built-in `kernel.Loop` plugin: `Loop{Model model.AgenticModel, Tools []tool.BaseTool, Handlers []adk.TypedChatModelAgentMiddleware[*schema.AgenticMessage], Config *Config}` with config prefix `eino.loop` (`internal_tools` defaults to `[compact_context]`); `Build` creates a typed ChatModelAgent (chat or ReAct) and returns an `adkruntime.Runtime`; `PluginName = "adk-chat"` |
| `skill` | Eino official skill middleware integration: `DirBackend` scans local `<dir>/*/SKILL.md`; `RemoteBackend` adapts an HTTP central prompt repository (JSON list/get, headers/auth, `ListPath`/`GetPath`); `Component` implements typed `adk.TypedChatModelAgentMiddleware[*schema.AgenticMessage]` using an injected `skill.Backend` or `eino.skill.dirs`; optional `AgentHub` / `ModelHub`; `NewTyped` remains Eino's implementation |
| `contextmeter` | shared context-window meter: `Meter{Window, Cfg, Estimate}`, config prefix `eino.context` (`window` default 300000), `Snapshot{Window, Used, Remaining, UsedPercent}`; default estimator = rough JSON bytes/4; injectable `Estimator` |
| `prompt` | `prompt.Static` (BeforeAgent appends stable text/file to instruction); `prompt.Dynamic` (WrapModel appends a Go-templated `<dynamic_context>` tail message for each call; template data `DynamicData{Now, Snapshot}`; never persisted) |
| `compact` | `compact.Component` typed middleware + always-present `compact_context(handoff)` tool: thresholds 70/90, hidden tail notices, next-model-node `state.Messages` replacement, `session.ReplaceHistory`, verbatim user transcript stored in `Extra`, `Auditor`/`Report` audit; raw tool events marked `Internal` |
| `hitl` | blocking HITL seams: `Questions` / `Approvals` services, `QuestionAnswerer` / `ApprovalAnswerer` / `Responder`, context-scoped answerers with `WithResponder` / `WithQuestionAnswerer` / `WithApprovalAnswerer`, audit records (`question.asked`/`answered`, `approval.asked`/`decided`), closed outcomes `allowed-once`/`rejected`/`cancelled`/`unavailable`; approvals fail closed |
| `askuser` | `askuser.Component` typed middleware + `ask_user_question` tool: structured questions, options with explicit `recommended` flag (recommended option first), multi-select, custom/skip answers; blocks on `hitl.Questions.Ask`; tool always present |
| `approval` | `approval.Component` typed middleware: policy `ask`/`never`, exact tool names + reasons; wraps Invokable/Streamable/Enhanced tool calls; only `allowed-once` runs the tool; one-shot grants; model-visible JSON refusal with `APPROVAL_*` codes; no tool-list change |
| `stream` | typed layer: `Normalize(kernel.Event) []stream.Event` (skips `Event.Internal`); `stream.Run` returns `*stream.Result` with `Text`, `Reasoning`, `ToolCalls`, `ToolResults`, `Messages`, `Usage`; kinds: text / reasoning / tool_call / tool_result / done |
| `callback` | callback facade: `callback.Run(ctx, rt, req, callback.Handlers{OnStart, OnStreamingText, OnReasoning, OnToolCall, OnToolResult, OnDone}) (*stream.Result, error)`; nil handlers skipped; handler errors stop the run |
| `channel/cli` | reusable terminal channel: `Run` REPL / `RunOnce`, event rendering (`[assistant]`, `[tool]`, `[tool result]`, optional reasoning/usage), implements `hitl.Responder` (numbered questions with `(recommended)`, approval `y/N` one-shot); tested against question/approval flows |
| `examples/codeviewer` | runnable HITL CLI demo: MiniMax agentic model + `list_files`/`read_file` workspace tools + askuser/recommended + per-read approval + session JSONL + CLI channel; sample repo and live transcripts live under `examples/codeviewer` |
| `agent` | data-driven runtime assembly: pure `Definition` (model + instruction + ordered tools allow-list + prompt/skills/compact/askuser/approval/session specs + context window); `Factory` (no ioc/YAML; models via `ChatConfig.NewChatModel`/`ModelBuilder`, per-agent middleware, loop, session/observer plugins); `ToolRegistry`; atomic versioned `Registry`; `Router` implementing `kernel.Runtime` (`Request.AgentID`, single-agent fallback, `agentID/sessionID` scoping) |
| `agent/ioc` | optional `RuntimeHost` adapter: binds `eino.agents.definitions` + shared tool/store/HITL/observer components, calls `agent.Registry.Load`, exposes Registry and a Router as Runtime; contains no construction logic |
| `observer` | `observer.Plugin` implements `kernel.RuntimePlugin`; calls `kernel.Observer` hooks at OnRunStart / OnEvent / OnRunEnd; read-only tap |
| `session` | `SessionEventStore` contract implementation: `JSONLStore` (append-only JSONL file plugin), `InMemoryStore`, `SelectEvents`, `ReplayMessages`, `LoadMessages`, `Plugin` (load history → optional `Compactor` → run → append input/output events; streaming chunks aggregated via `Event.StreamID` + `schema.ConcatAgenticMessages`; `ReplaceHistory(ctx, messages)` lets in-loop middleware (compact) persist a `messages_replaced` event and discards pre-replacement outputs) |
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
prompt/tool injection via adkchat, prompt Static/Dynamic tail placement, contextmeter
snapshots, compact 70/90 thresholds, total handoff/user-transcript state
replacement, session persistence, auditor reports and Internal event filtering;
HITL recommendation/validation, answerer precedence, fail-closed approval
outcomes, side-effect prevention, all four tool-wrapper forms, audit pairs, CLI
channel question/approval flows and REPL exit, agent Definition/Factory/Registry/
Router per-agent isolation, session scoping, askuser+approval wiring through the
factory, tool registry, ioc RuntimeHost definitions; effect/events/assembly cases
live in the ioc repo.

## Non-goals for now

- No reimplementation of agent loops, tool-calling loops, model adapters,
  checkpointing: that is Eino/eino-ext.
- No concrete HTTP/SSE/WeChat/DingTalk channel yet; the terminal channel lives in
  `channel/cli`, and the channel contract is ready for those separate packages/plugins.
- No provider-exact tokenizer or observer sink yet; session has built-in in-memory and single-process file stores only (no database / multi-process backend). Compaction is implemented inside the ReAct loop (`compact`), not as an out-of-band summarization service. HITL is blocking and in-process: no durable pending interaction or Eino interrupt/resume path yet. The agent layer covers built-in middleware only; custom handler specs, subagent/DeepAgent collaboration and distributed registry/definition storage are future work.
- No classic `*schema.Message` / `model.BaseChatModel` compatibility; the model path is agentic-only.

## v0.2 roadmap (remaining)

1. `channel/http`: protocol adapters for OpenAI `/chat/completions`,
   `/responses`, Anthropic `/messages` and a custom endpoint; SSE pass-through
   from `kernel.Event`.
2. Additional durable session backends; session loading, the event-store subset
   and in-loop threshold compaction already live in `session` / `compact`.
3. HITL transport: HTTP/SSE interaction frames + answer endpoints (CLI responder already lives in `channel/cli`), then durable pending questions and Eino interrupt/resume if needed.
4. Observer sinks: `slog` + OpenTelemetry-compatible spans (the `observer.Plugin` wiring exists).
5. Multi-agent collaboration: AgentTool/DeepAgent wrappers, custom HandlerSpec registry, distributed registry/definition storage.
6. Channel adapters for WeChat Work / DingTalk.
7. Channel lifecycle: start/stop as ioc `ApplicationRunnerWithContext` /
   `CloserComponentWithContext` components.

Done in this pass: agentic-only model layer (`model.AgenticModel` / `*schema.AgenticMessage`, eino-ext `agenticopenai`), typed ADK runner, loop plugin seam `kernel.Loop` + built-in `loop/adkchat`, typed `stream` layer, `callback` facade, `observer.Plugin` hook wiring, Eino 0.10-alpha-shaped session loading (`session` package), built-in skill middleware wiring (`skill` package + `adkchat.Loop.Handlers`), the HTTP `skill.RemoteBackend`, plus `contextmeter`, stable/dynamic prompt plugins, the in-loop `compact` plugin with audit and internal-event filtering, blocking HITL (`hitl`, `askuser`, `approval`), and the runtime agent layer (`agent` Definition/Factory/ToolRegistry/Registry/Router + `agent/ioc` adapter).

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
- Stable prompt content goes in `Instruction`; volatile prompts/notices must be
  appended to a copy at the model-input tail via `WrapModel`, never written into
  state or session history.
- Compaction replaces state only at the next model node after an explicit handoff
  tool call; persistence goes through `session.ReplaceHistory` so old events stay
  append-only. Internal framework tools must be listed in `internal_tools` so
  `Event.Internal` hides them from default renderers.
- The agent Factory is the only construction recipe; ioc only binds parameters and
  calls it. Definition stays pure data; Channel only knows `kernel.Runtime`.
- Multi-agent independent routing uses `Registry` + `Router`; session keys are
  scoped `agentID/sessionID`, and `Request.AgentID`/`RunInfo.AgentID` carry identity.
- HITL keeps two separate seams: `ask_user_question` gathers information and is
  never permission; forced tool approval lives in `approval` middleware and only
  `allowed-once` runs the tool body. Approvals fail closed and grants are one-shot.
  Answerers may be per-run (context) or ioc components; return `hitl.ErrNotHandled`
  to delegate along the chain.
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
