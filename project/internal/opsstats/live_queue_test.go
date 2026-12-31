package opsstats

import (
	"context"
	"errors"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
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

func TestAllChannelLiveQueueHasNoChannelRestriction(t *testing.T) {
	if strings.Contains(allChannelQueueSQL, "channel_scope=$1") || strings.Contains(allChannelQueueSQL, "$1") {
		t.Fatal("all-channel queue must not require a channel parameter")
	}
	if !strings.Contains(allChannelQueueSQL, "FROM public.generation_jobs j") ||
		!strings.Contains(allChannelQueueSQL, "FROM live_jobs j") {
		t.Fatal("all-channel queue must materialize and project generation jobs")
	}
	for _, alias := range []string{"state_evidence", "job_state", "job_review"} {
		if strings.Count(allChannelQueueSQL, "OFFSET 0) "+alias) != 1 {
			t.Errorf("missing projection barrier for %s", alias)
		}
	}
}

func TestLiveQueueAggregatesAicostPostingsOnce(t *testing.T) {
	for _, query := range []string{channelQueueSQL, allChannelQueueSQL} {
		if strings.Count(query, "FROM public.wallet_ledger\n   WHERE entry_type='generation_aicost_adjustment'") != 1 ||
			!strings.Contains(query, "COALESCE(live_adjustment.points,0)") ||
			strings.Contains(query, "to_jsonb(a)->>'settled_ledger_job_id'") {
			t.Fatal("live queue must aggregate AICost postings once by job and owner")
		}
	}
}

func TestLiveQueueOnDemandStopsOnCanceledContext(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	s := &Service{}
	snapshot := s.LiveQueueOnDemand(ctx)
	if !snapshot.Stale || !errors.Is(ctx.Err(), context.Canceled) {
		t.Fatal("canceled request should not read the database")
	}
}

type queueTestDB struct {
	calls   atomic.Int32
	started chan struct{}
	release chan struct{}
	err     error
}

func (db *queueTestDB) BeginTx(context.Context, pgx.TxOptions) (pgx.Tx, error) {
	panic("unexpected transaction")
}
func (db *queueTestDB) QueryRow(ctx context.Context, _ string, _ ...any) pgx.Row {
	db.calls.Add(1)
	return queueTestRow{ctx: ctx, db: db}
}

type queueTestRow struct {
	ctx context.Context
	db  *queueTestDB
}

func (r queueTestRow) Scan(dest ...any) error {
	select {
	case r.db.started <- struct{}{}:
	case <-r.ctx.Done():
		return r.ctx.Err()
	}
	select {
	case <-r.ctx.Done():
		return r.ctx.Err()
	case <-r.db.release:
		if r.db.err != nil {
			return r.db.err
		}
		*dest[3].(*int64) = 7
		return nil
	}
}

func TestLiveQueueCachesFailureAndPreservesSample(t *testing.T) {
	db := &queueTestDB{started: make(chan struct{}, 1), release: make(chan struct{}), err: errors.New("unavailable")}
	close(db.release)
	s := &Service{db: db}
	stamp := time.Now().UTC()
	s.recordLiveQueue(Queue{Running: 3}, stamp, nil)
	for range 2 {
		snap := s.LiveQueueOnDemand(context.Background())
		if snap.Queue == nil || snap.Queue.Running != 3 || !snap.Stale || !snap.SampledAt.Equal(stamp) {
			t.Fatalf("failure lost previous sample: %+v", snap)
		}
	}
	if db.calls.Load() != 1 {
		t.Fatalf("failed query was not cached: %d", db.calls.Load())
	}
}

func TestLiveQueueCoalescesAndCaches(t *testing.T) {
	db := &queueTestDB{started: make(chan struct{}, 1), release: make(chan struct{})}
	s := &Service{db: db}
	var wg sync.WaitGroup
	for range 20 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			snap := s.LiveQueueOnDemand(context.Background())
			if snap.Queue == nil || snap.Queue.Running != 7 || snap.Stale {
				t.Errorf("bad snapshot: %+v", snap)
			}
		}()
	}
	<-db.started
	close(db.release)
	wg.Wait()
	_ = s.LiveQueueOnDemand(context.Background())
	if db.calls.Load() != 1 {
		t.Fatalf("queries = %d", db.calls.Load())
	}
}

func TestLiveQueueCanceledLeaderCanRetry(t *testing.T) {
	db := &queueTestDB{started: make(chan struct{}, 1), release: make(chan struct{})}
	s := &Service{db: db}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() { defer close(done); s.LiveQueueOnDemand(ctx) }()
	<-db.started
	cancel()
	<-done
	close(db.release)
	snap := s.LiveQueueOnDemand(context.Background())
	if db.calls.Load() != 2 || snap.Queue == nil || snap.Queue.Running != 7 || snap.Stale {
		t.Fatalf("retry failed: calls=%d snapshot=%+v", db.calls.Load(), snap)
	}
}
