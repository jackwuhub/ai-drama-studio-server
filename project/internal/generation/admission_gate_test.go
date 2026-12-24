package generation

import (
	"context"
	"errors"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

func TestAdmissionGateSeparatesUsersAndCleansCanceledWaiters(t *testing.T) {
	var gate admissionGate
	release, _, err := gate.acquire(context.Background(), "first")
	if err != nil {
		t.Fatal(err)
	}
	other, _, err := gate.acquire(context.Background(), "second")
	if err != nil {
		t.Fatal(err)
	}
	other()
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() {
		unlock, _, err := gate.acquire(ctx, "first")
		if unlock != nil {
			unlock()
		}
		done <- err
	}()
	deadline := time.Now().Add(time.Second)
	for {
		gate.mu.Lock()
		waiting := gate.users["first"].refs == 2
		gate.mu.Unlock()
		if waiting {
			break
		}
		if time.Now().After(deadline) {
			cancel()
			release()
			t.Fatal("waiter did not enter the gate")
		}
		time.Sleep(time.Millisecond)
	}
	cancel()
	if err := <-done; !errors.Is(err, context.Canceled) {
		t.Fatalf("waiting request: %v", err)
	}
	release()
	release()
	gate.mu.Lock()
	defer gate.mu.Unlock()
	if len(gate.users) != 0 {
		t.Fatalf("unused slots remain: %d", len(gate.users))
	}
}

func TestAdmissionGateSerializesOnlyAdmission(t *testing.T) {
	var gate admissionGate
	var active, overlap atomic.Int32
	var workers sync.WaitGroup
	for range 100 {
		workers.Add(1)
		go func() {
			defer workers.Done()
			unlock, _, err := gate.acquire(context.Background(), "same")
			if err != nil {
				t.Error(err)
				return
			}
			if active.Add(1) != 1 {
				overlap.Add(1)
			}
			time.Sleep(time.Microsecond)
			active.Add(-1)
			unlock()
		}()
	}
	workers.Wait()
	if overlap.Load() != 0 {
		t.Fatal("same wallet admissions overlapped")
	}
}

func TestParallelAdmissionGateCancelsAndReleases(t *testing.T) {
	var gate parallelAdmissionGate
	releases := make([]func(), 0, 12)
	for i := 0; i < 12; i++ {
		release, _, err := gate.acquire(t.Context())
		if err != nil {
			t.Fatal(err)
		}
		releases = append(releases, release)
	}
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Millisecond)
	defer cancel()
	if release, _, err := gate.acquire(ctx); !errors.Is(err, context.DeadlineExceeded) || release != nil {
		t.Fatalf("full gate did not cancel: %v", err)
	}
	for _, release := range releases {
		release()
		release()
	}
	release, _, err := gate.acquire(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	release()
}
