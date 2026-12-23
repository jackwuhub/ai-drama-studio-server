package generation

import (
	"testing"
	"time"
)

func TestRealtimeTextDispatchSnapshotIsLocalAndRolling(t *testing.T) {
	now := time.Unix(1000, 0)
	s := &Service{}
	if got := s.RealtimeTextDispatch(now); got.Enabled {
		t.Fatalf("unconfigured snapshot: %+v", got)
	}
	s.AsyncText = &AsyncTextOptions{Quota: func(string, string) (string, time.Duration) { return "scope", 5 * time.Millisecond }}
	first := s.realtimeTextQueue("first")
	first.pending <- struct{}{}
	s.realtimeTextQueue("second").pending <- struct{}{}
	s.realtimeTextMetrics.record(now.Add(-300*time.Second), true)
	s.realtimeTextMetrics.record(now.Add(-299*time.Second), false)
	s.realtimeTextMetrics.record(now, true)
	if got := s.RealtimeTextDispatch(now); got != (RealtimeTextDispatchSnapshot{Enabled: true, Waiting: 2, Admitted5m: 1, Throttled5m: 1}) {
		t.Fatalf("local snapshot: %+v", got)
	}
	<-first.pending
	if got := s.RealtimeTextDispatch(now.Add(300 * time.Second)); got != (RealtimeTextDispatchSnapshot{Enabled: true, Waiting: 1}) {
		t.Fatalf("expired snapshot: %+v", got)
	}
}
