package workermetrics

import (
	"testing"
	"time"
)

func TestRateLimitCountsAndThrottlesLogs(t *testing.T) {
	now := time.Now()
	root := new(Reconciliation)
	lane := root.Lane(LaneDelivery)
	if n, log := lane.RecordRateLimit(now); n != 1 || !log {
		t.Fatalf("first: %d %v", n, log)
	}
	if n, log := lane.RecordRateLimit(now.Add(time.Second)); n != 2 || log {
		t.Fatalf("second: %d %v", n, log)
	}
	if n, log := lane.RecordRateLimit(now.Add(time.Minute)); n != 3 || !log {
		t.Fatalf("minute: %d %v", n, log)
	}
	if got := root.Read(now).RateLimited; got != 3 {
		t.Fatalf("aggregate: %d", got)
	}
}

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

func TestWorkerLanesReportIndependentLocalStateAndControlScope(t *testing.T) {
	now := time.Now().UTC()
	w := new(Reconciliation)
	dispatch := w.Lane(LaneDispatch)
	delivery := w.Lane(LaneDelivery)
	billing := w.Lane(LaneBilling)
	dispatch.StartTask(now)
	for i := 0; i < 2; i++ {
		billing.StartTask(now)
	}
	delivery.Heartbeat(now)
	billing.RecordError(ErrorScanFailed, now)
	w.Heartbeat(now)
	w.SetControlState(true, true)
	snapshot := w.Read(now)
	if len(snapshot.Lanes) != 5 || snapshot.Active != 2 || snapshot.State != "restarting" {
		t.Fatalf("aggregate: %+v", snapshot)
	}
	for i, kind := range lanesInOrder {
		if lane := snapshot.Lanes[i]; lane.Kind != string(kind) || lane.ControlAvailable || lane.Scope != "local_api" {
			t.Fatalf("lane %d: %+v", i, lane)
		}
	}
	if got := snapshot.Lanes[0]; got.State != "busy" || got.Active != 1 || got.LastError != nil {
		t.Fatalf("dispatcher mislabeled: %+v", got)
	}
	if got := snapshot.Lanes[3]; got.State != "restarting" || got.Active != 2 || got.LastError == nil {
		t.Fatalf("billing: %+v", got)
	}
	if snapshot.Lanes[1].LastError != nil || snapshot.Lanes[4].State != "not_configured" {
		t.Fatalf("state leaked between lanes: %+v", snapshot.Lanes)
	}
	billing.ScanRecovered(ErrorScanFailed, now.Add(time.Second))
	if got := billing.Read(now.Add(time.Second)); got.LastError.RecoveredAt.IsZero() || !snapshot.Lanes[3].LastError.RecoveredAt.IsZero() {
		t.Fatalf("snapshots should not share a mutable error: %+v", got)
	}
}
