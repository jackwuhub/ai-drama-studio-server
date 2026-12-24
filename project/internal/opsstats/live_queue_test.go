package opsstats

import (
	"context"
	"errors"
	"strings"
	"sync"
	"testing"
	"time"
)

func TestLiveQueuePreservesLastSuccessfulSample(t *testing.T) {
	s := &Service{}
	if snapshot := s.LiveQueue(); snapshot.Queue != nil || snapshot.SampledAt != nil || !snapshot.Stale {
		t.Fatalf("unexpected initial snapshot: %+v", snapshot)
	}
	stamp := time.Now().UTC()
	s.recordLiveQueue(Queue{Running: 7}, stamp, nil)
	if snapshot := s.LiveQueue(); snapshot.Queue.Running != 7 || snapshot.Stale || !snapshot.SampledAt.Equal(stamp) {
		t.Fatalf("unexpected successful snapshot: %+v", snapshot)
	}
	s.recordLiveQueue(Queue{Running: 99}, stamp.Add(time.Second), context.DeadlineExceeded)
	if snapshot := s.LiveQueue(); snapshot.Queue.Running != 7 || !snapshot.Stale || !snapshot.SampledAt.Equal(stamp) {
		t.Fatalf("failed refresh replaced last sample: %+v", snapshot)
	}
	s.recordLiveQueue(Queue{Running: 2}, stamp.Add(time.Second), nil)
	if snapshot := s.LiveQueue(); snapshot.Queue.Running != 2 || snapshot.Stale {
		t.Fatalf("recovery did not replace sample: %+v", snapshot)
	}
	s.recordLiveQueue(Queue{}, stamp.Add(-2*liveMaxAge), nil)
	if !s.LiveQueue().Stale {
		t.Fatal("old sample must be marked stale even without a recorded error")
	}
}

func TestLiveQueueConcurrentReaders(t *testing.T) {
	s := &Service{}
	var wg sync.WaitGroup
	for i := 0; i < 10; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for j := 0; j < 100; j++ {
				s.recordLiveQueue(Queue{Running: int64(j)}, time.Now(), nil)
				_ = s.LiveQueue()
			}
		}()
	}
	wg.Wait()
}

func TestLiveQueueQueryKeepsEvidenceProjectionsBounded(t *testing.T) {
	for _, alias := range []string{"state_evidence", "job_state", "job_review"} {
		if strings.Count(channelQueueSQL, "OFFSET 0) "+alias) != 1 {
			t.Errorf("missing projection barrier for %s", alias)
		}
	}
	if strings.Contains(queueSQL, "OFFSET 0") {
		t.Fatal("live query optimization must not change the shared projection")
	}
}

func TestRunLiveStopsOnCanceledContext(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	s := &Service{}
	s.RunLive(ctx)
	if !s.LiveQueue().Stale || !errors.Is(ctx.Err(), context.Canceled) {
		t.Fatal("canceled worker should not read the database")
	}
}
