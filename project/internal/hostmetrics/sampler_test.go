package hostmetrics

import (
	"context"
	"testing"
)

func TestCPUCountsDeltaWithoutDoubleCountingGuest(t *testing.T) {
	before, ok := parseCPU("cpu 100 0 30 400 10 0 0 1 9 0\ncpu0 1 2 3 4")
	after, ok2 := parseCPU("cpu 150 0 30 430 30 0 0 1 22 0\n")
	if !ok || !ok2 || before.total != 541 || after.total != 641 {
		t.Fatalf("unexpected counters: %+v %+v", before, after)
	}
	if pct := cpuPercent(before, after); pct == nil || *pct != 50 {
		t.Fatalf("unexpected CPU delta: %v", pct)
	}
	if cpuPercent(after, before) != nil || cpuPercent(cpuCounters{}, after) != nil {
		t.Fatal("negative counters and startup cannot be reported as zero")
	}
}

func TestMemoryUsesMemAvailableAndDoesNotInventFallback(t *testing.T) {
	total, used, ok := parseMemory("MemTotal: 240 kB\nMemFree: 20 kB\nMemAvailable: 160 kB\n")
	if !ok || total != 245760 || used != 81920 {
		t.Fatalf("unexpected memory: %d %d %t", total, used, ok)
	}
	if _, _, ok := parseMemory("MemTotal: 10 kB\nMemFree: 5 kB"); ok {
		t.Fatal("MemFree does not substitute for MemAvailable")
	}
	if _, _, ok := parseMemory("MemTotal: 10 kB\nMemAvailable: 0 kB"); !ok {
		t.Fatal("zero available memory is a real measurement")
	}
}

func TestSampleCanceledContext(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	s := Sampler{}
	if sample := s.Sample(ctx); sample.Scope != "local_host" || !sample.SampledAt.IsZero() {
		t.Fatal("incorrect host scope")
	}
}
