// Package kernel defines eino-ioc's channel/runtime contracts.
//
// The layering is:
//
//	Channel -> kernel.Request -> Runtime.Run -> kernel.Event -> Channel
//
// Eino and eino-ext provide the agent runtime (ADK Runner, ReAct/chat loops,
// models). eino-ioc supplies the pluginized assembly around it: channels on
// the outside and replaceable plugin seams (sessions, compaction, observers,
// logging, tracing) around the runtime.
//
// Implementations register as ordinary ioc components. Interfaces such as
// []Observer or []RuntimePlugin can be collected by ioc's interface-slice
// injection (wire:""), which makes "everything is a plugin" a wiring detail
// rather than a new framework.
package kernel
