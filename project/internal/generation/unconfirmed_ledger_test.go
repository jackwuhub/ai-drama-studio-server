package generation

import (
	"context"
	"math/big"
	"strings"
	"testing"
	"time"

	"ai-drama-studio-server/internal/aicosttest"
)

func TestLedgerCheckBatchRunsBoundedConcurrentChecks(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	started := make(chan struct{}, ledgerAuditConcurrency)
	release := make(chan struct{})
	done := make(chan struct{})
	go func() {
		defer close(done)
		executor := newTaskExecutor(ctx, map[taskKind]int{taskBilling: ledgerAuditConcurrency}, nil)
		defer executor.stop()
		runLedgerCheckBatch(ctx, executor, func(work context.Context) {
			started <- struct{}{}
			select {
			case <-release:
			case <-work.Done():
			}
		})
	}()
	defer close(release)
	for range ledgerAuditConcurrency {
		select {
		case <-started:
		case <-time.After(3 * time.Second):
			t.Fatal("ledger checks did not start concurrently")
		}
	}
	select {
	case <-done:
		t.Fatal("batch finished before checks completed")
	default:
	}
	cancel()
	select {
	case <-done:
	case <-time.After(3 * time.Second):
		t.Fatal("batch did not stop after cancellation")
	}
}

func TestUnconfirmedLedgerAmountsPreserveEvidence(t *testing.T) {
	for _, tc := range []struct {
		name  string
		usage aicosttest.UsageSummary
		ok    bool
	}{
		{"matched", aicosttest.UsageSummary{LogCount: 2, ConsumeUSD: big.NewRat(73, 500000), RefundUSD: big.NewRat(1, 500000)}, true},
		{"no evidence", aicosttest.UsageSummary{ConsumeUSD: new(big.Rat), RefundUSD: new(big.Rat)}, false},
		{"not exactly representable", aicosttest.UsageSummary{LogCount: 1, ConsumeUSD: big.NewRat(1, 3), RefundUSD: new(big.Rat)}, false},
		{"refund exceeds consume", aicosttest.UsageSummary{LogCount: 1, ConsumeUSD: new(big.Rat), RefundUSD: big.NewRat(1, 500000)}, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			consume, refund, ok := unconfirmedLedgerAmounts(tc.usage)
			if ok != tc.ok || ok && (consume != "0.000146000000" || refund != "0.000002000000") {
				t.Fatalf("consume=%s refund=%s ok=%v", consume, refund, ok)
			}
		})
	}
}

func TestOutstandingLedgerClaimUsesSubmissionAgeAndNeverClaimsPostedCharge(t *testing.T) {
	for _, want := range []string{
		`j.status='submit_unknown' AND c.status='unknown' AND c.submitted_at <= statement_timestamp()-interval '10 minutes'`,
		`j.status='running' AND to_jsonb(c)->>'observed_result' IS NULL AND c.submitted_at <= statement_timestamp()-interval '5 minutes'`,
		`AND NOT (j.capability='text' AND c.status='running' AND j.updated_at > statement_timestamp()-interval '5 minutes')`,
		`j.status='settlement_pending' AND c.status='succeeded'`,
		`NULLIF(c.upstream_request_id,'') IS NOT NULL`,
		`l.entry_type='generation_charge' AND l.source_id=j.id`,
		`a.checked_at <= statement_timestamp()-interval '5 minutes'`,
	} {
		if !strings.Contains(claimUnconfirmedLedgerSQL, want) {
			t.Errorf("missing eligibility predicate %s", want)
		}
	}
	if strings.Count(claimUnconfirmedLedgerSQL, "j.capability='text'") != 1 || !strings.Contains(claimUnconfirmedLedgerSQL, ledgerRecoverableMediaSQL) {
		t.Fatal("claim inadvertently excludes media tasks")
	}
}

func TestWorkerBillRejectsMissingOrMismatchedQuota(t *testing.T) {
	u := aicosttest.UsageSummary{LogCount: 1, ConsumeUSD: big.NewRat(1, 10), RefundUSD: new(big.Rat)}
	for _, quota := range []*big.Int{nil, big.NewInt(500001), big.NewInt(500000)} {
		u.QuotaPerUSD = quota
		_, _, ok := verifiedLedgerBill(u, 500000)
		if ok != (quota != nil && quota.Int64() == 500000) {
			t.Fatalf("quota %v: verified=%t", quota, ok)
		}
	}
}
