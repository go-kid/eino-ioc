// Package einoioc connects the CloudWeGo Eino LLM framework with go-kid/ioc.
//
// It provides:
//   - ChatModelComponent: binds an "eino.chat" config subtree to an
//     OpenAI-compatible Eino AgenticModel (eino-ext agenticopenai). Other
//     components inject it through the model.AgenticModel interface with the
//     ioc wire tag.
//   - QualifiedModel: wraps an agentic model so ioc's qualifier-based selection
//     (wire:",qualifier=fast") can choose between several models.
//   - ModelPostProcessor: an ioc ComponentPostProcessor that decorates every
//     model.AgenticModel after initialization (token budgets, tracing, retry).
//   - TokenBudget and BudgetModel: a small total-token budget guard.
//
// The runtime output can be consumed at three levels: the raw kernel.Event
// stream from kernel.Runtime.Run, classified events with an aggregate result in
// package stream (stream.Normalize / stream.Run / stream.Result), or the
// function-handler facade in package callback. observer.Plugin wires
// kernel.Observer hooks into a RuntimePlugin chain.
//
// The session package adds Eino 0.10-alpha-shaped session history loading:
// SessionEventStore event log, InMemoryStore/JSONLStore, and a Plugin that loads
// history before a run and appends the new turn after it.
//
// The skill package integrates Eino's official skill middleware: DirBackend
// reads SKILL.md directories, RemoteBackend calls an HTTP prompt repository,
// Component builds the typed middleware, and adkchat.Loop.Handlers receives it
// as an ioc-injected handler.
//
// Prompt layering and context compaction share a context-window meter:
// contextmeter.Meter estimates the window; prompt.Static appends stable
// instruction text; prompt.Dynamic appends a templated tail message via
// WrapModel without persisting it; and compact.Component exposes the
// compact_context(handoff) tool, swaps state at the next model node after the
// handoff, and persists a messages_replaced event through session.ReplaceHistory.
// compact.Auditor receives handoff reports for logs/trace; internal compact tool
// events are marked kernel.Event.Internal and hidden by stream/callback.
//
// The hitl package adds blocking human-in-the-loop seams: askuser.Component
// registers the model-facing ask_user_question tool (structured questions with
// an explicit recommended option), while approval.Component enforces
// system-required, one-shot, fail-closed human approval before matching tool
// bodies run. Answers are supplied by hitl.QuestionAnswerer/ApprovalAnswerer
// components or per-run context responders; hitl.Auditor records asked/decided
// pairs. adkruntime attaches kernel.RunInfo for session/run correlation.
//
// channel/cli is a reusable terminal channel: it reads user turns, renders
// assistant/tool events, implements hitl.Responder (numbered questions with a
// recommended marker and one-shot approval prompts) and supports REPL or
// one-shot execution. examples/codeviewer wires the full HITL viewer demo.
//
// The agent package adds data-driven runtime assembly: Agent Definition is pure
// config, Factory builds a per-agent kernel.Runtime from it, ToolRegistry scopes
// tools by name, and Registry/Router provide atomic multi-agent resolution and
// AgentID routing. agent/ioc is an optional RuntimeHost adapter that only binds
// eino.agents.definitions and shared dependencies before calling the Factory.
//
// The runtime contracts live in package kernel. Messages are
// *schema.AgenticMessage only: the classic *schema.Message / BaseChatModel
// path is intentionally unsupported. Agent loops are build-time plugins
// implementing kernel.Loop; see loop/adkchat for the built-in ADK
// ChatModelAgent loop and adkruntime for the lower-level ADK Runner adapter.
//
// ioc components are already-constructed values. Constructors that need a
// context (for example agenticopenai.NewChatModel) are called from the ioc
// lifecycle callback AfterPropertiesSet(ctx).
package einoioc
