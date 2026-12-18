// Package contextmeter estimates how much of an AgenticModel's context window is
// in use. prompt.Dynamic and compact share the same Meter so context usage and
// thresholds cannot drift apart.
package contextmeter

import (
	"encoding/json"
	"math"

	"github.com/cloudwego/eino/schema"
)

// DefaultWindow is the context window used when no configuration is provided.
const DefaultWindow = 300000

// Config is the optional ioc config subtree, bound from "eino.context".
type Config struct {
	Window int `yaml:"window" json:"window"`
}

// Snapshot is a point-in-time context-window measurement. UsedPercent is 0..100+.
type Snapshot struct {
	Window      int
	Used        int
	Remaining   int
	UsedPercent float64
}

// Ratio returns Used/Window as a 0..1+ fraction.
func (s Snapshot) Ratio() float64 {
	if s.Window <= 0 {
		return 0
	}
	return float64(s.Used) / float64(s.Window)
}

// Estimator replaces the default byte-based token estimator.
type Estimator func(messages []*schema.AgenticMessage, tools []*schema.ToolInfo) int

// Meter is a shared context-window measuring component. The zero value is usable
// and defaults to DefaultWindow. Register it as an ioc component to configure
// eino.context.window or to provide a custom Estimator in code.
type Meter struct {
	// Window is the total context window in tokens. If zero, Config.Window or
	// DefaultWindow is used.
	Window int
	Cfg    *Config `prefix:"eino.context,required=false"`
	// Estimate optionally replaces the built-in rough JSON-byte/4 estimate.
	Estimate Estimator `yaml:"-" json:"-"`
}

// AfterPropertiesSet applies eino.context.window and the default window.
func (m *Meter) AfterPropertiesSet() error {
	if m == nil {
		return nil
	}
	if m.Window <= 0 && m.Cfg != nil && m.Cfg.Window > 0 {
		m.Window = m.Cfg.Window
	}
	if m.Window <= 0 {
		m.Window = DefaultWindow
	}
	return nil
}

// WindowSize returns the effective context window in tokens.
func (m *Meter) WindowSize() int {
	if m != nil && m.Window > 0 {
		return m.Window
	}
	return DefaultWindow
}

// Snapshot measures messages and tool definitions against the effective window.
func (m *Meter) Snapshot(messages []*schema.AgenticMessage, tools []*schema.ToolInfo) Snapshot {
	window := m.WindowSize()
	estimate := estimateJSON
	if m != nil && m.Estimate != nil {
		estimate = m.Estimate
	}
	used := estimate(messages, tools)
	if used < 0 {
		used = 0
	}
	remaining := window - used
	if remaining < 0 {
		remaining = 0
	}
	return Snapshot{
		Window:      window,
		Used:        used,
		Remaining:   remaining,
		UsedPercent: math.Round(float64(used)/float64(window)*1000) / 10,
	}
}

// estimateJSON is a deliberately conservative provider-independent estimate:
// four bytes of JSON-serialized messages/tools per token (UTF-8 bytes, so CJK
// text tends to over-estimate rather than under-estimate).
func estimateJSON(messages []*schema.AgenticMessage, tools []*schema.ToolInfo) int {
	bytes := 0
	for _, msg := range messages {
		if msg == nil {
			continue
		}
		if data, err := json.Marshal(msg); err == nil {
			bytes += len(data)
		}
	}
	for _, ti := range tools {
		if ti == nil {
			continue
		}
		if data, err := json.Marshal(ti); err == nil {
			bytes += len(data)
		}
	}
	if bytes == 0 {
		return 0
	}
	return (bytes + 3) / 4
}
