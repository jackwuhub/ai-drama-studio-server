package generation

import (
	"ai-drama-studio-server/internal/config"
	"ai-drama-studio-server/internal/jobs"
	"context"
	"errors"
	"github.com/jackc/pgx/v5"
	"os"
	"reflect"
	"sort"
	"strings"
	"sync"
	"testing"
	"time"
)

// Explicit read-only audit. No business handlers, upstream requests or writes
// are executed against the supplied database.
func TestWorkerHistoricalReadOnlyRouting(t *testing.T) {
	if os.Getenv("WORKER_READONLY_AUDIT") != "1" {
		t.Skip("read-only audit not requested")
	}
	cfg, err := config.Load(os.Getenv)
	if err != nil {
		t.Fatal("audit configuration unavailable")
	}
	url := cfg.DatabaseURL
	ctx, cancel := context.WithTimeout(t.Context(), 90*time.Second)
	defer cancel()
	conn, err := pgx.Connect(ctx, url)
	if err != nil {
		t.Fatal("audit connection failed")
	}
	defer conn.Close(context.Background())
	tx, err := conn.BeginTx(ctx, pgx.TxOptions{AccessMode: pgx.ReadOnly, IsoLevel: pgx.RepeatableRead})
	if err != nil {
		t.Fatal("read-only transaction failed")
	}
	defer tx.Rollback(context.Background())
	if _, err = tx.Exec(ctx, "SET LOCAL statement_timeout = '10s'"); err != nil {
		t.Fatal("audit timeout setup failed")
	}
	rows, err := tx.Query(ctx, "SELECT status,count(*) FROM public.generation_jobs GROUP BY status ORDER BY status")
	if err != nil {
		t.Fatal("status scan failed")
	}
	total := 0
	for rows.Next() {
		var state string
		var n int
		if rows.Scan(&state, &n) != nil {
			t.Fatal("status scan failed")
		}
		total += n
		t.Logf("status=%s count=%d", state, n)
	}
	rows.Close()
	if rows.Err() != nil {
		t.Fatal("status scan failed")
	}
	r := repository{tx: tx}
	type lane struct {
		name string
		kind taskKind
		scan func(string) ([]pendingDispatch, error)
	}
	lanes := []lane{}
	lanes = append(lanes, lane{name: "media_deadline", kind: taskProcessingFailed, scan: func(cursor string) ([]pendingDispatch, error) {
		return r.pendingMediaDeadlines(ctx, cursor)
	}})
	for _, name := range []string{"delivery", responseBillingLane, statementBillLane} {
		lanes = append(lanes, lane{name: name, kind: taskBilling, scan: func(cursor string) ([]pendingDispatch, error) {
			return r.pendingDispatchLaneForScopes(ctx, cursor, name, "", true)
		}})
	}
	lanes[1].kind = taskProcessing
	if token := os.Getenv("AICOST_API_KEY"); token != "" {
		ref := AICostCredentialReference(token)
		for _, final := range []bool{false, true} {
			name := "aicost_response"
			if final {
				name = "aicost_original"
			}
			lanes = append(lanes, lane{name: name, kind: taskBilling, scan: func(cursor string) ([]pendingDispatch, error) { return r.pendingAICostBills(ctx, cursor, ref, final) }})
		}
	}
	for _, l := range lanes {
		var items []pendingDispatch
		cursor := ""
		seen := map[string]bool{}
		for {
			page, err := l.scan(cursor)
			if err != nil {
				t.Fatalf("%s scan failed", l.name)
			}
			if len(page) == 0 {
				break
			}
			for _, d := range page {
				if seen[d.JobID] || d.JobID <= cursor {
					t.Fatalf("%s duplicate or unordered", l.name)
				}
				seen[d.JobID] = true
				items = append(items, d)
				cursor = d.JobID
			}
		}
		// Exercise the new scheduler with the actual selected identities, replacing
		// the handler with a non-mutating observation.
		if len(items) > 0 {
			work, stop := context.WithCancel(ctx)
			e := newTaskExecutor(work, map[taskKind]int{l.kind: 100, l.kind.retryKind(): 20}, nil)
			got := make(chan pendingDispatch, len(items))
			done := make(chan struct{})
			exhausted := false
			go func() {
				defer close(done)
				ticker := time.NewTicker(time.Millisecond)
				defer ticker.Stop()
				runReconciliationScheduler(work, ticker.C, reconciliationScheduler{
					executor: e, kind: l.kind, concurrency: 100, timeout: time.Second,
					scan: func(_ context.Context, c string) ([]pendingDispatch, error) {
						if exhausted {
							return nil, nil
						}
						if c == "" {
							return items, nil
						}
						for i, d := range items {
							if d.JobID == c {
								if i+1 < len(items) {
									return items[i+1:], nil
								}
								exhausted = true
								return nil, nil
							}
						}
						return nil, nil
					},
					refresh: func(_ context.Context, d pendingDispatch) error { got <- d; return nil },
				})
			}()
			received := map[string]bool{}
			for len(received) < len(items) {
				select {
				case d := <-got:
					if received[d.JobID] || !seen[d.JobID] {
						stop()
						<-done
						e.stop()
						t.Fatalf("%s duplicate or unexpected dispatch", l.name)
					}
					received[d.JobID] = true
				case <-ctx.Done():
					stop()
					<-done
					e.stop()
					t.Fatalf("%s dispatch timeout", l.name)
				}
			}
			stop()
			<-done
			e.stop()
		}
		t.Logf("lane=%s selected=%d routed=%d", l.name, len(items), len(items))
	}
	// Inspect the same predicates used by the submission and ledger scanners
	// without executing their UPDATE, claim or locking clauses.
	candidate, _, ok := strings.Cut(claimUnconfirmedLedgerSQL, "), claimed AS")
	if !ok {
		t.Fatal("ledger audit query changed")
	}
	candidate = strings.Replace(candidate, "LIMIT 1 FOR UPDATE OF c SKIP LOCKED", "", 1)
	candidate += ") SELECT count(*) FROM candidate"
	var ledgerCandidates, timeoutCandidates, recoveryCandidates int
	if err := tx.QueryRow(ctx, candidate).Scan(&ledgerCandidates); err != nil {
		t.Fatal("ledger candidate scan failed")
	}
	if err := tx.QueryRow(ctx, "SELECT count(*) FROM public.generation_jobs j JOIN public.upstream_calls c ON c.job_id=j.id AND c.sequence_no=1 WHERE "+unconfirmedTimeoutPredicate).Scan(&timeoutCandidates); err != nil {
		t.Fatal("timeout candidate scan failed")
	}
	if err := tx.QueryRow(ctx, "SELECT count(*) FROM public.generation_jobs j JOIN public.upstream_calls c ON c.job_id=j.id AND c.sequence_no=1 WHERE ("+recoverableSubmissionPredicate+") OR ("+recoverableRunningPredicate+")").Scan(&recoveryCandidates); err != nil {
		t.Fatal("recovery candidate scan failed")
	}
	t.Logf("ledger_candidates=%d timeout_candidates=%d recovery_candidates=%d", ledgerCandidates, timeoutCandidates, recoveryCandidates)
	t.Logf("historical rows=%d; routing only, business writes and upstream calls not replayed", total)
}

// Compare the existing read projection with the same projection reached
// through the new executor. This never executes settlement or delivery.
func TestWorkerHistoricalReadOnlyProjectionParity(t *testing.T) {
	if os.Getenv("WORKER_READONLY_AUDIT") != "1" {
		t.Skip("read-only audit not requested")
	}
	cfg, err := config.Load(os.Getenv)
	if err != nil {
		t.Fatal("audit configuration unavailable")
	}
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Minute)
	defer cancel()
	conn, err := pgx.Connect(ctx, cfg.DatabaseURL)
	if err != nil {
		t.Fatal("audit connection failed")
	}
	defer conn.Close(context.Background())
	tx, err := conn.BeginTx(ctx, pgx.TxOptions{AccessMode: pgx.ReadOnly, IsoLevel: pgx.RepeatableRead})
	if err != nil {
		t.Fatal("read-only transaction failed")
	}
	defer tx.Rollback(context.Background())
	if _, err = tx.Exec(ctx, "SET LOCAL statement_timeout = '10s'"); err != nil {
		t.Fatal("timeout setup failed")
	}
	rows, err := tx.Query(ctx, "SELECT id::text,user_id::text FROM public.generation_jobs ORDER BY id")
	if err != nil {
		t.Fatal("history scan failed")
	}
	var items []pendingDispatch
	for rows.Next() {
		var d pendingDispatch
		if rows.Scan(&d.JobID, &d.UserID) != nil {
			t.Fatal("history scan failed")
		}
		items = append(items, d)
	}
	rows.Close()
	if rows.Err() != nil {
		t.Fatal("history scan failed")
	}
	r := repository{tx: tx}
	type projection struct {
		record dispatchRecord
		err    error
	}
	baseline := make(map[string]projection, len(items))
	for _, d := range items {
		record, err := r.readDispatch(ctx, d.UserID, "", d.JobID, false)
		baseline[d.JobID] = projection{record, err}
		if err != nil && !errors.Is(err, jobs.ErrNotFound) && !errors.Is(err, ErrEvidence) {
			t.Fatal("baseline projection read failed")
		}
	}
	work, stop := context.WithCancel(ctx)
	executor := newTaskExecutor(work, map[taskKind]int{taskProcessing: 100, taskProcessingFailed: 20}, nil)
	defer func() { stop(); executor.stop() }()
	var mu sync.Mutex
	var compared, unavailable, mismatches int
	completed := make(chan struct{}, len(items))
	done := make(chan struct{})
	ticks := time.NewTicker(10 * time.Millisecond)
	defer ticks.Stop()
	exhausted := false
	go func() {
		defer close(done)
		runReconciliationScheduler(work, ticks.C, reconciliationScheduler{
			executor: executor, kind: taskProcessing, concurrency: 100, timeout: 30 * time.Second,
			scan: func(_ context.Context, cursor string) ([]pendingDispatch, error) {
				if exhausted {
					return nil, nil
				}
				start := sort.Search(len(items), func(i int) bool { return items[i].JobID > cursor })
				if start >= len(items) {
					exhausted = true
					return nil, nil
				}
				end := min(start+100, len(items))
				return items[start:end], nil
			},
			refresh: func(_ context.Context, d pendingDispatch) error {
				mu.Lock()
				defer mu.Unlock()
				actual, err := r.readDispatch(ctx, d.UserID, "", d.JobID, false)
				expected := baseline[d.JobID]
				if err != nil || expected.err != nil {
					if !(errors.Is(err, jobs.ErrNotFound) && errors.Is(expected.err, jobs.ErrNotFound)) && !(errors.Is(err, ErrEvidence) && errors.Is(expected.err, ErrEvidence)) {
						mismatches++
					} else {
						unavailable++
					}
				} else if !reflect.DeepEqual(actual, expected.record) {
					mismatches++
				} else {
					compared++
				}
				completed <- struct{}{}
				return nil
			},
		})
	}()
	for range items {
		select {
		case <-completed:
		case <-ctx.Done():
			stop()
			<-done
			t.Fatal("projection comparison timed out")
		}
	}
	stop()
	<-done
	mu.Lock()
	defer mu.Unlock()
	t.Logf("history=%d matching_projections=%d unavailable_in_both=%d mismatches=%d; read-only projection comparison", len(items), compared, unavailable, mismatches)
	if mismatches != 0 {
		t.Fatal("historical projection mismatch")
	}
	if compared+unavailable != len(items) {
		t.Fatal("historical projection count mismatch")
	}
}

// Compare persisted accounting evidence for every historical job without
// invoking a provider or posting any ledger entries. Adjusted and legacy jobs
// are counted separately because their original charge can differ from net cost.
func TestWorkerHistoricalReadOnlyAccountingEvidence(t *testing.T) {
	if os.Getenv("WORKER_READONLY_AUDIT") != "1" {
		t.Skip("read-only audit not requested")
	}
	cfg, err := config.Load(os.Getenv)
	if err != nil {
		t.Fatal("audit configuration unavailable")
	}
	ctx, cancel := context.WithTimeout(t.Context(), 60*time.Second)
	defer cancel()
	conn, err := pgx.Connect(ctx, cfg.DatabaseURL)
	if err != nil {
		t.Fatal("audit connection failed")
	}
	defer conn.Close(context.Background())
	tx, err := conn.BeginTx(ctx, pgx.TxOptions{AccessMode: pgx.ReadOnly, IsoLevel: pgx.RepeatableRead})
	if err != nil {
		t.Fatal("read-only transaction failed")
	}
	defer tx.Rollback(context.Background())
	if _, err = tx.Exec(ctx, "SET LOCAL statement_timeout='10s'"); err != nil {
		t.Fatal("timeout setup failed")
	}
	rows, err := tx.Query(ctx, `WITH evidence AS (
		SELECT j.status,j.charged_points,j.refunded_points,
		  (SELECT coalesce(sum(a.delta_points),0) FROM public.xiaoxiao_billing_adjustments a WHERE a.job_id=j.id) AS xiao_adjustment,
		  (SELECT coalesce(sum(a.delta_points),0) FROM public.aicost_settlement_adjustments a WHERE a.job_id=j.id) AS aicost_adjustment,
		  (SELECT count(*) FROM public.usage_records u WHERE u.job_id=j.id) AS usage_count,
		  (SELECT coalesce(sum(u.user_charged_points),0) FROM public.usage_records u WHERE u.job_id=j.id) AS usage_points,
		  (SELECT count(*) FROM public.wallet_ledger l WHERE l.user_id=j.user_id AND l.source_id IN (j.id,j.reservation_id) AND l.entry_type='generation_charge') AS charge_count,
		  (SELECT coalesce(sum(-(l.delta_available+l.delta_reserved)),0) FROM public.wallet_ledger l
		   WHERE l.user_id=j.user_id AND l.source_id IN (j.id,j.reservation_id) AND l.entry_type='generation_charge') AS ledger_points
		FROM public.generation_jobs j
	) SELECT status,count(*),
	  count(*) FILTER (WHERE charged_points>0 AND charge_count=0),
	  count(*) FILTER (WHERE charge_count>1),
	  count(*) FILTER (WHERE charge_count>0 AND ledger_points<>charged_points),
	  count(*) FILTER (WHERE usage_count>0 AND usage_points<>charged_points),
	  count(*) FILTER (WHERE charge_count>0 AND ledger_points<>charged_points-refunded_points),
	  count(*) FILTER (WHERE usage_count>0 AND usage_points<>charged_points-refunded_points),
	  count(*) FILTER (WHERE charge_count>0 AND ledger_points+xiao_adjustment+aicost_adjustment<>charged_points-refunded_points),
	  count(*) FILTER (WHERE xiao_adjustment<>0 OR aicost_adjustment<>0)
	FROM evidence GROUP BY status ORDER BY status`)
	if err != nil {
		t.Fatal("accounting evidence scan failed")
	}
	defer rows.Close()
	total := 0
	for rows.Next() {
		var status string
		var count, missing, duplicate, ledgerMismatch, usageMismatch, ledgerNetDiff, usageNetDiff, adjustedDiff, adjusted int
		if err := rows.Scan(&status, &count, &missing, &duplicate, &ledgerMismatch, &usageMismatch, &ledgerNetDiff, &usageNetDiff, &adjustedDiff, &adjusted); err != nil {
			t.Fatal("accounting evidence scan failed")
		}
		total += count
		t.Logf("status=%s jobs=%d charged_without_original_ledger=%d duplicate_original_ledger=%d original_ledger_diff=%d usage_diff=%d ledger_vs_net_diff=%d usage_vs_net_diff=%d ledger_with_adjustments_vs_net_diff=%d adjusted=%d", status, count, missing, duplicate, ledgerMismatch, usageMismatch, ledgerNetDiff, usageNetDiff, adjustedDiff, adjusted)
	}
	if rows.Err() != nil {
		t.Fatal("accounting evidence scan failed")
	}
	t.Logf("accounting evidence inspected=%d; adjustments and legacy records require separate interpretation", total)
	rows.Close()
	details, err := tx.Query(ctx, `WITH evidence AS (
		SELECT j.id,COALESCE(o.display_name,'unknown') AS model,j.charged_points-j.refunded_points AS net,
		  (SELECT coalesce(sum(u.user_charged_points),0) FROM public.usage_records u WHERE u.job_id=j.id) AS usage,
		  (SELECT count(*) FROM public.usage_records u WHERE u.job_id=j.id) AS usage_count,
		  (SELECT count(*) FROM public.xiaoxiao_billing_adjustments a WHERE a.job_id=j.id) +
		  (SELECT count(*) FROM public.aicost_settlement_adjustments a WHERE a.job_id=j.id) AS adjustments
		FROM public.generation_jobs j LEFT JOIN public.model_offerings o ON o.id=j.offering_id
	) SELECT model,count(*),count(*) FILTER (WHERE adjustments>0),sum(net-usage)::text
	  FROM evidence WHERE usage_count>0 AND usage<>net GROUP BY model ORDER BY count(*) DESC LIMIT 20`)
	if err != nil {
		t.Fatal("accounting detail scan failed")
	}
	defer details.Close()
	for details.Next() {
		var model string
		var count, adjusted int
		var delta string
		if err := details.Scan(&model, &count, &adjusted, &delta); err != nil {
			t.Fatal("accounting detail scan failed")
		}
		t.Logf("usage_vs_net model=%s count=%d with_provider_adjustment=%d task_net_minus_usage=%s", model, count, adjusted, delta)
	}
	if details.Err() != nil {
		t.Fatal("accounting detail scan failed")
	}
	details.Close()
	linked, err := tx.Query(ctx, `WITH sources AS (
		SELECT id AS source_id,id AS job_id FROM public.generation_jobs
		UNION ALL SELECT reservation_id,id FROM public.generation_jobs WHERE reservation_id IS NOT NULL
		UNION ALL SELECT id,job_id FROM public.xiaoxiao_billing_adjustments
		UNION ALL SELECT id,job_id FROM public.aicost_settlement_adjustments
	), ledger AS (
		SELECT coalesce(l.settled_ledger_job_id,s.job_id) AS job_id,
		  sum(-(l.delta_available+l.delta_reserved)) AS points
		FROM public.wallet_ledger l LEFT JOIN sources s ON s.source_id=l.source_id
		WHERE l.entry_type IN ('generation_charge','generation_refund','generation_ledger_adjustment','generation_statement_adjustment','generation_aicost_adjustment')
		  AND coalesce(l.settled_ledger_job_id,s.job_id) IS NOT NULL
		GROUP BY coalesce(l.settled_ledger_job_id,s.job_id)
	), evidence AS (
		SELECT coalesce(o.display_name,'unknown') AS model,j.charged_points-j.refunded_points AS net,
		  coalesce(l.points,0) AS ledger,
		  (SELECT coalesce(sum(u.user_charged_points),0) FROM public.usage_records u WHERE u.job_id=j.id) AS usage,
		  (SELECT count(*) FROM public.usage_records u WHERE u.job_id=j.id) AS usage_count
		FROM public.generation_jobs j LEFT JOIN ledger l ON l.job_id=j.id
		LEFT JOIN public.model_offerings o ON o.id=j.offering_id
	) SELECT model,count(*),count(*) FILTER (WHERE ledger<>net),count(*) FILTER (WHERE ledger<>usage)
	  FROM evidence WHERE usage_count>0 AND (ledger<>net OR ledger<>usage)
	  GROUP BY model ORDER BY count(*) DESC LIMIT 20`)
	if err != nil {
		t.Fatal("linked ledger scan failed")
	}
	defer linked.Close()
	for linked.Next() {
		var model string
		var count, netDiff, usageDiff int
		if err := linked.Scan(&model, &count, &netDiff, &usageDiff); err != nil {
			t.Fatal("linked ledger scan failed")
		}
		t.Logf("linked ledger model=%s jobs=%d ledger_vs_net_diff=%d ledger_vs_usage_diff=%d", model, count, netDiff, usageDiff)
	}
	if linked.Err() != nil {
		t.Fatal("linked ledger scan failed")
	}
	linked.Close()
	refunds, err := tx.Query(ctx, `SELECT entry_type,count(*),sum(delta_available)::text,
	  count(*) FILTER (WHERE EXISTS (SELECT 1 FROM public.generation_jobs j WHERE j.id=l.source_id OR j.reservation_id=l.source_id))
	  FROM public.wallet_ledger l WHERE entry_type IN ('generation_refund','generation_statement_adjustment','generation_ledger_adjustment','generation_aicost_adjustment')
	  GROUP BY entry_type ORDER BY entry_type`)
	if err != nil {
		t.Fatal("refund evidence scan failed")
	}
	defer refunds.Close()
	for refunds.Next() {
		var kind, amount string
		var count, direct int
		if err := refunds.Scan(&kind, &count, &amount, &direct); err != nil {
			t.Fatal("refund evidence scan failed")
		}
		t.Logf("ledger_type=%s entries=%d available_delta=%s directly_linked_to_job=%d", kind, count, amount, direct)
	}
	if refunds.Err() != nil {
		t.Fatal("refund evidence scan failed")
	}
	refunds.Close()
	var owners, matchingOwners, missingOwners int
	var expectedRefund, actualRefund string
	err = tx.QueryRow(ctx, `WITH differences AS (
	  SELECT j.user_id, sum(u.points-(j.charged_points-j.refunded_points)) AS expected
	  FROM public.generation_jobs j JOIN LATERAL (
	    SELECT sum(user_charged_points) AS points FROM public.usage_records WHERE job_id=j.id
	  ) u ON u.points IS NOT NULL
	  WHERE u.points<>j.charged_points-j.refunded_points
	  GROUP BY j.user_id
	), refunds AS (
	  SELECT user_id,sum(delta_available) AS paid FROM public.wallet_ledger
	  WHERE entry_type='generation_refund' GROUP BY user_id
	) SELECT count(*),count(*) FILTER (WHERE d.expected=r.paid),
	  count(*) FILTER (WHERE r.user_id IS NULL),coalesce(sum(d.expected),0)::text,coalesce(sum(r.paid),0)::text
	  FROM differences d LEFT JOIN refunds r ON r.user_id=d.user_id`).Scan(&owners, &matchingOwners, &missingOwners, &expectedRefund, &actualRefund)
	if err != nil {
		t.Fatal("refund owner evidence scan failed")
	}
	t.Logf("difference_owners=%d matching_refund_totals=%d missing_refund_owners=%d expected=%s linked_owner_refunds=%s", owners, matchingOwners, missingOwners, expectedRefund, actualRefund)

}
