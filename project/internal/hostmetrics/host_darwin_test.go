//go:build cgo

package hostmetrics

import "testing"

func TestDarwinHostSensors(t *testing.T) {
	if counters, ok := hostCPU(); !ok || counters.idle > counters.total {
		t.Fatalf("CPU counters unavailable: %+v", counters)
	}
	if total, used, ok := hostMemory(); !ok || used > total {
		t.Fatalf("memory counters unavailable: %d / %d", used, total)
	}
}
