// Package kernel defines eino-ioc's channel/runtime contracts.
//
// The layering is:
//
//	Channel -> kernel.Request -> Runtime.Run -> kernel.Event -> Channel
//
// Eino and eino-ext provide the agent runtime (ADK Runner, ReAct/chat loops,
// agentic models and tools). eino-ioc supplies the pluginized assembly around
// it: channels on the outside, replaceable plugin seams (sessions, compaction,
// observers, logging, tracing) around the runtime, and loops as build-time
// plugins implementing kernel.Loop (for example loop/adkchat).
//
// Implementations register as ordinary ioc components. Interfaces such as
// []Observer, []RuntimePlugin or a single kernel.Loop can be collected by ioc's
// interface-slice injection (wire:""), which makes "everything is a plugin" a
// wiring detail rather than a new framework.
//
// Request.Messages and Event.Message use *schema.AgenticMessage only. The old
// *schema.Message / model.BaseChatModel path is intentionally not supported.
package kernel
