package workermetrics

import (
	"testing"
	"time"
)

func TestReconciliationIsActualLocalLoopTelemetry(t *testing.T) {
	now := time.Now().UTC()
	w := new(Reconciliation)
	if s := w.Read(now); s.State != "not_configured" || s.Active != 0 {
		t.Fatalf("not started: %+v", s)
	}
	w.Beat(now, false)
	if s := w.Read(now); s.State != "idle" || s.Scope != "local_api" || !s.HeartbeatAt.Equal(now) {
		t.Fatalf("idle: %+v", s)
	}
	w.Beat(now.Add(time.Second), true)
	if s := w.Read(now.Add(10 * time.Second)); s.State != "busy" || s.Active != 1 {
		t.Fatalf("busy: %+v", s)
	}
	if s := w.Read(now.Add(2 * time.Minute)); s.State != "stale" || s.Active != 0 {
		t.Fatalf("stale: %+v", s)
	}
	w.Stop()
	if s := w.Read(now.Add(2 * time.Minute)); s.State != "not_configured" || s.Active != 0 {
		t.Fatalf("stopped: %+v", s)
	}
}

func TestReconciliationTracksConcurrentWorkAcrossHeartbeats(t *testing.T) {
	now := time.Now()
	w := new(Reconciliation)
	for i := 0; i < 6; i++ {
		w.StartTask(now)
	}
	w.Heartbeat(now.Add(time.Second))
	if got := w.Read(now.Add(time.Second)); got.Active != 6 || got.State != "busy" {
		t.Fatalf("active: %+v", got)
	}
	for i := 0; i < 7; i++ {
		w.FinishTask(now.Add(2 * time.Second))
	}
	if got := w.Read(now.Add(2 * time.Second)); got.Active != 0 || got.State != "idle" {
		t.Fatalf("idle: %+v", got)
	}
	w.StartTask(now.Add(3 * time.Second))
	w.Stop()
	if got := w.Read(now.Add(3 * time.Second)); got.Active != 0 || got.State != "not_configured" {
		t.Fatalf("stopped: %+v", got)
	}
}

func TestReconciliationKeepsSafeLatestErrorAndControlState(t *testing.T) {
	now := time.Now().UTC()
	w := new(Reconciliation)
	w.SetControlState(true, false)
	w.RecordError(ErrorScanFailed, now)
	got := w.Read(now)
	if !got.ControlAvailable || got.Restarting || got.LastError == nil || got.LastError.Code != ErrorScanFailed || !got.LastError.OccurredAt.Equal(now) {
		t.Fatalf("worker snapshot %+v", got)
	}
	w.SetControlState(true, true)
	if got := w.Read(now); !got.Restarting {
		t.Fatalf("restart state missing: %+v", got)
	}
	w.RecordError(ErrorLedgerHTTPStatus, now.Add(time.Second))
	if got := w.Read(now.Add(time.Second)); got.LastError.Code != ErrorLedgerHTTPStatus {
		t.Fatalf("latest safe error not retained: %+v", got.LastError)
	}
}
