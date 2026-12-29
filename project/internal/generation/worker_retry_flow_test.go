package generation

import (
	"context"
	"errors"
	"sync/atomic"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgconn"
)

// Exercise the settlement handler through the scheduler, including a failed
// database attempt, a retry on the failure pool, and replay after executor restart.
func TestWorkerBillingFailureRetryAndRestartReplay(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	e := newTaskExecutor(ctx, map[taskKind]int{taskBilling: 1, taskBillingFailed: 1}, nil)
	defer func() { cancel(); e.stop() }()
	req := postpayRequest()
	due := "2.500002"
	dbFailure := errors.New("simulated wallet database failure")
	first := append(postpayReadSteps("settlement_pending", "succeeded", &due, "0.000000"),
		rowStep("u.usage_dimensions=", true), writeStep("INSERT INTO public.wallets"),
		storeStep{sql: "FROM public.wallets", row: storeRow{err: dbFailure}})
	post := append(postpayReadSteps("settlement_pending", "succeeded", &due, "0.000000"),
		rowStep("u.usage_dimensions=", true))
	post = append(post, postpayWalletSteps("10.000000")...)
	post = append(post, writeStep("UPDATE public.api_keys"), writeStep("UPDATE public.wallets"),
		storeStep{sql: "INSERT INTO public.wallet_ledger", exec: func(args []any) (pgconn.CommandTag, error) {
			if args[2] != "generation_charge" || args[3] != testJob || args[4] != "-2.500002" {
				t.Errorf("incorrect retry charge: %v", args)
			}
			return pgconn.NewCommandTag("INSERT 0 1"), nil
		}}, writeStep("UPDATE public.usage_records"), writeStep("UPDATE public.generation_jobs"))
	replay := append(postpayReadSteps("succeeded", "succeeded", &due, due), rowStep("u.usage_dimensions=", true))
	attempts := make(chan error, 2)
	var n atomic.Int32
	ticks := make(chan time.Time)
	done := make(chan struct{})
	go func() {
		defer close(done)
		runReconciliationScheduler(ctx, ticks, reconciliationScheduler{
			executor: e, kind: taskBilling, concurrency: 1, timeout: time.Minute,
			scan: func(context.Context, string) ([]pendingDispatch, error) {
				return []pendingDispatch{{JobID: testJob, UserID: testUser}}, nil
			},
			refresh: func(ctx context.Context, _ pendingDispatch) error {
				steps := first
				if n.Add(1) > 1 {
					steps = post
				}
				tx := &storeTx{t: t, steps: steps}
				got, err := (Store{}).SettlePostpayTx(ctx, tx, req)
				if len(tx.steps) != 0 {
					t.Errorf("unconsumed SQL steps: %d", len(tx.steps))
				}
				if err == nil && (got.Status != Succeeded || got.ChargedPoints.String() != due || got.Replayed) {
					t.Errorf("unexpected retry result: %+v", got)
				}
				attempts <- err
				return err
			},
		})
	}()
	if err := waitExecutorSignal(t, attempts); !errors.Is(err, dbFailure) {
		t.Fatalf("first attempt: %v", err)
	}
	// The normal pool is occupied before the next scan. The retry must use
	// the failure pool to make progress.
	blocked := make(chan struct{})
	submitExecutorTest(t, e, taskBilling, func() { close(blocked); <-ctx.Done() })
	waitExecutorSignal(t, blocked)
	ticks <- time.Now()
	if err := waitExecutorSignal(t, attempts); err != nil {
		t.Fatalf("retry: %v", err)
	}
	cancel()
	waitExecutorSignal(t, done)
	e.stop()

	err := runFixtureWorker(t.Context(), taskBilling, pendingDispatch{JobID: testJob}, func(ctx context.Context) error {
		tx := &storeTx{t: t, steps: replay}
		got, err := (Store{}).SettlePostpayTx(ctx, tx, req)
		if err != nil || !got.Replayed || got.ChargedPoints.String() != due || len(tx.steps) != 0 {
			t.Errorf("restart replay: %+v, %v, remaining=%d", got, err, len(tx.steps))
		}
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
}

func TestWorkerTimeoutAndRestartRescan(t *testing.T) {
	for _, kind := range []taskKind{taskProcessing, taskBilling} {
		t.Run(string(kind), func(t *testing.T) {
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			e := newTaskExecutor(ctx, map[taskKind]int{kind: 1, kind.retryKind(): 1}, nil)
			defer e.stop()
			ticks := make(chan time.Time)
			attempts := make(chan struct{}, 4)
			done := make(chan struct{})
			var calls atomic.Int32
			var persisted atomic.Bool
			go func() {
				defer close(done)
				runReconciliationScheduler(ctx, ticks, reconciliationScheduler{
					executor: e, kind: kind, concurrency: 1, timeout: 20 * time.Millisecond,
					scan: func(context.Context, string) ([]pendingDispatch, error) {
						if persisted.Load() {
							return nil, nil
						}
						return []pendingDispatch{{JobID: testJob}}, nil
					},
					refresh: func(work context.Context, _ pendingDispatch) error {
						if calls.Add(1) == 1 {
							<-work.Done()
							attempts <- struct{}{}
							return nil // The scheduler must still recognize the deadline.
						}
						persisted.Store(true)
						attempts <- struct{}{}
						return nil
					},
				})
			}()
			waitExecutorSignal(t, attempts)
			blocked := make(chan struct{})
			submitExecutorTest(t, e, kind, func() { close(blocked); <-ctx.Done() })
			waitExecutorSignal(t, blocked)
			ticks <- time.Now()
			waitExecutorSignal(t, attempts)
			cancel()
			waitExecutorSignal(t, done)
			if !persisted.Load() || calls.Load() != 2 {
				t.Fatalf("retry count=%d persisted=%t", calls.Load(), persisted.Load())
			}

			// A fresh executor scans the persisted state and must not repeat a
			// completed operation after process restart.
			restarted := newTaskExecutor(t.Context(), map[taskKind]int{kind: 1, kind.retryKind(): 1}, nil)
			defer restarted.stop()
			restartCtx, stop := context.WithCancel(t.Context())
			defer stop()
			scanned := make(chan struct{}, 1)
			restartDone := make(chan struct{})
			go func() {
				defer close(restartDone)
				runReconciliationScheduler(restartCtx, make(chan time.Time), reconciliationScheduler{
					executor: restarted, kind: kind, concurrency: 1, timeout: time.Second,
					scan: func(context.Context, string) ([]pendingDispatch, error) {
						scanned <- struct{}{}
						if persisted.Load() {
							return nil, nil
						}
						return []pendingDispatch{{JobID: testJob}}, nil
					},
					refresh: func(context.Context, pendingDispatch) error { calls.Add(1); return nil },
				})
			}()
			waitExecutorSignal(t, scanned)
			stop()
			waitExecutorSignal(t, restartDone)
			if calls.Load() != 2 {
				t.Fatalf("restart duplicated completed work: %d", calls.Load())
			}
		})
	}
}
