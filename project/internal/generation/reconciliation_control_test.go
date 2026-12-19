package generation

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"sync/atomic"
	"testing"
	"time"

	"ai-drama-studio-server/internal/workermetrics"
)

func TestReconciliationControllerBoundsAndDeduplicatesRequests(t *testing.T) {
	monitor := new(workermetrics.Reconciliation)
	controller := NewReconciliationController(&Service{}, nil, monitor)
	controller.started = true
	monitor.SetControlState(true, false)

	if !controller.TriggerReconciliation("run-key-unique-0001") {
		t.Fatal("first manual scan rejected")
	}
	if !controller.TriggerReconciliation("run-key-unique-0001") {
		t.Fatal("idempotent replay was not acknowledged")
	}
	if controller.TriggerReconciliation("run-key-unique-0002") {
		t.Fatal("rapid second manual scan bypassed cooldown")
	}
	if !controller.TriggerReconciliation("run-key-unique-0001") {
		t.Fatal("replay of a previously accepted request was throttled")
	}
	if controller.RestartReconciliation("run-key-unique-0001") {
		t.Fatal("idempotency key was reused for a different action")
	}
	if got := len(controller.manual); got != 1 {
		t.Fatalf("expected a single queued signal, got %d", got)
	}
	requestHash := sha256.Sum256([]byte("run-key-unique-0001"))
	if got := controller.accepted[hex.EncodeToString(requestHash[:])]; got != "run" {
		t.Fatalf("raw idempotency key was retained: %q", got)
	}

	controller.lastTrigger = time.Now().Add(-manualReconciliationCooldown)
	if !controller.RestartReconciliation("restart-key-unique-0001") {
		t.Fatal("restart request rejected")
	}
	if got := monitor.Read(time.Now()); !got.Restarting || !got.ControlAvailable {
		t.Fatalf("restart telemetry not updated: %+v", got)
	}
}

func TestReconciliationControllerRestartWaitsBeforeReplacement(t *testing.T) {
	monitor := new(workermetrics.Reconciliation)
	started := make(chan chan struct{}, 2)
	var active atomic.Int32
	var overlap atomic.Bool
	controller := NewReconciliationController(&Service{}, nil, monitor)
	controller.runner = func(ctx context.Context, _ <-chan time.Time) {
		if active.Add(1) != 1 {
			overlap.Store(true)
		}
		defer active.Add(-1)
		stopped := make(chan struct{})
		started <- stopped
		<-ctx.Done()
		close(stopped)
	}

	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() { defer close(done); controller.Run(ctx) }()
	first := receiveScheduler(t, started)
	if !controller.RestartReconciliation("operator:restart-unique-key") {
		t.Fatal("restart not accepted")
	}
	select {
	case <-first:
	case <-time.After(time.Second):
		t.Fatal("restart did not cancel old worker")
	}
	second := receiveScheduler(t, started)
	select {
	case <-first:
	default:
		t.Fatal("replacement started before old worker exited")
	}
	if overlap.Load() {
		t.Fatal("old and replacement worker overlapped")
	}
	if got := monitor.Read(time.Now()); got.Restarting || !got.ControlAvailable {
		t.Fatalf("restart state did not settle: %+v", got)
	}
	cancel()
	receiveScheduler(t, done)
	select {
	case <-second:
	default:
		t.Fatal("replacement worker did not exit")
	}
}
