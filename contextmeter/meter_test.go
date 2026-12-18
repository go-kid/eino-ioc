package contextmeter_test

import (
	"testing"

	"github.com/cloudwego/eino/schema"
	"github.com/go-kid/eino-ioc/contextmeter"
)

func TestMeterDefaultsAndConfig(t *testing.T) {
	var zero contextmeter.Meter
	if got := zero.WindowSize(); got != contextmeter.DefaultWindow {
		t.Fatalf("zero window = %d, want %d", got, contextmeter.DefaultWindow)
	}
	snap := zero.Snapshot(nil, nil)
	if snap.Window != contextmeter.DefaultWindow || snap.Used != 0 || snap.Remaining != contextmeter.DefaultWindow || snap.Ratio() != 0 {
		t.Fatalf("zero snapshot = %+v", snap)
	}

	cfgMeter := &contextmeter.Meter{Cfg: &contextmeter.Config{Window: 128000}}
	if err := cfgMeter.AfterPropertiesSet(); err != nil {
		t.Fatal(err)
	}
	if got := cfgMeter.WindowSize(); got != 128000 {
		t.Fatalf("configured window = %d", got)
	}
}

func TestMeterSnapshotWithEstimator(t *testing.T) {
	m := &contextmeter.Meter{Window: 1000, Estimate: func([]*schema.AgenticMessage, []*schema.ToolInfo) int { return 700 }}
	snap := m.Snapshot([]*schema.AgenticMessage{schema.UserAgenticMessage("hi")}, nil)
	if snap.Used != 700 || snap.Remaining != 300 || snap.UsedPercent != 70 || snap.Ratio() != 0.7 {
		t.Fatalf("snapshot = %+v ratio=%v", snap, snap.Ratio())
	}
	over := (&contextmeter.Meter{Window: 100, Estimate: func([]*schema.AgenticMessage, []*schema.ToolInfo) int { return 150 }}).Snapshot(nil, nil)
	if over.Remaining != 0 || over.UsedPercent != 150 {
		t.Fatalf("over snapshot = %+v", over)
	}
}

func TestMeterDefaultEstimateCountsMessagesAndTools(t *testing.T) {
	m := &contextmeter.Meter{Window: 10000}
	small := m.Snapshot([]*schema.AgenticMessage{schema.UserAgenticMessage("hello")}, nil)
	large := m.Snapshot([]*schema.AgenticMessage{schema.UserAgenticMessage("hello hello hello hello hello")}, []*schema.ToolInfo{{Name: "add", Desc: "add two integers"}})
	if small.Used <= 0 || large.Used <= small.Used {
		t.Fatalf("small=%+v large=%+v", small, large)
	}
}
