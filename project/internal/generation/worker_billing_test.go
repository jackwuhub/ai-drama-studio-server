package generation

import (
	"errors"
	"strings"
	"testing"

	"ai-drama-studio-server/internal/models"
	"github.com/jackc/pgx/v5/pgconn"
)

var workerTestPrice = models.PriceSource{PriceMultiplier: "2", AICostBilling: &models.AICostBilling{Group: "estimate"}}

func workerBillingRead(status, callStatus string, due *string, charged string) []storeStep {
	return []storeStep{rowStep("FOR NO KEY UPDATE", testUser),
		rowStep("FOR UPDATE OF j,c", status, callStatus, testKey, "upstream-request", "image", []byte(postpayTestRule), due, &charged,
			workerTestPrice, "0.000000", "execution")}
}

func TestWorkerSettlesUnknownWithoutCompletingAndReplays(t *testing.T) {
	call := unconfirmedLedgerCall{job: testJob, call: testCall, owner: testUser, request: "upstream-request"}
	d := dispatchRecord{Status: "submit_unknown", LedgerPriced: true}
	e := PostpayEvidence{Source: "upstream_log", UpstreamEventID: call.request, ConsumeRaw: "1.000000000000", RefundRaw: "0.250000000000"}
	due := "1.500000"
	steps := append(workerBillingRead(d.Status, "unknown", nil, "0.000000"), rowStep("SELECT EXISTS", false),
		writeStep("UPDATE public.unconfirmed_submission_checks"), rowStep("submitted_at <= statement_timestamp()-interval '10 minutes'", true),
		writeStep("UPDATE public.upstream_calls SET consume_raw"),
		storeStep{sql: "INSERT INTO public.usage_records", exec: func(args []any) (pgconn.CommandTag, error) {
			if args[2] != call.request || string(args[3].([]byte)) != "{}" {
				t.Fatalf("early charge must not invent usage: %v", args)
			}
			return pgconn.NewCommandTag("INSERT 0 1"), nil
		}}, writeStep("SET due_points="))
	steps = append(steps, postpayWalletSteps("10.000000")...)
	steps = append(steps, writeStep("UPDATE public.api_keys"), writeStep("UPDATE public.wallets"),
		storeStep{sql: "INSERT INTO public.wallet_ledger", exec: func(args []any) (pgconn.CommandTag, error) {
			if args[2] != "generation_charge" || args[3] != testJob || args[4] != "-1.500000" {
				t.Fatalf("wrong early posting: %v", args)
			}
			return pgconn.NewCommandTag("INSERT 0 1"), nil
		}}, writeStep("SET user_charged_points="), storeStep{sql: "SET charged_points=", exec: func(args []any) (pgconn.CommandTag, error) {
			if len(args) != 2 || args[1] != due {
				t.Fatalf("unexpected job charge update: %v", args)
			}
			return pgconn.NewCommandTag("UPDATE 1"), nil
		}})
	tx := &storeTx{t: t, steps: steps}
	r := repository{tx: tx}
	if err := r.applyWorkerBill(t.Context(), call, d, models.AICostUSDPricing{}, e); err != nil || len(tx.steps) != 0 {
		t.Fatalf("early settlement: %v, remaining %d", err, len(tx.steps))
	}
	tx.steps = append(workerBillingRead(d.Status, "unknown", &due, due), rowStep("SELECT EXISTS", true))
	if err := r.applyWorkerBill(t.Context(), call, d, models.AICostUSDPricing{}, e); err != nil || len(tx.steps) != 0 {
		t.Fatalf("replay: %v, remaining %d", err, len(tx.steps))
	}
}

func TestLateResultFinalizesEarlyChargeWithoutSecondDebit(t *testing.T) {
	due := "1.500000"
	req := postpayRequest()
	req.Evidence.Source = "upstream_log"
	req.Evidence.UpstreamEventID = "upstream-request"
	tx := &storeTx{t: t, steps: append(workerBillingRead("running", "accepted", &due, due), rowStep("SELECT EXISTS", true),
		writeStep("observed_result IS NOT NULL"), writeStep("SET usage_dimensions="), writeStep("result_reference=NULLIF"))}
	got, err := (Store{}).SettlePostpayTx(t.Context(), tx, req)
	if err != nil || got.Status != Succeeded || !got.Replayed || got.ChargedPoints.String() != due || len(tx.steps) != 0 {
		t.Fatalf("late result: %+v, %v, remaining %d", got, err, len(tx.steps))
	}
}

func TestWorkerAuditDoesNotChargeRunningRecentOrUnverifiedSubmissions(t *testing.T) {
	call := unconfirmedLedgerCall{job: testJob, call: testCall, owner: testUser, request: "upstream-request"}
	for _, tc := range []struct {
		name, status, callStatus, eventID, refund string
		audit, ageCheck                           bool
		want                                      error
	}{
		{"running", "running", "accepted", call.request, "0", true, false, nil},
		{"failed", "failed", "failed", call.request, "0", false, false, nil},
		{"under ten minutes", "submit_unknown", "unknown", call.request, "0", true, true, nil},
		{"fully refunded", "submit_unknown", "unknown", call.request, "1.000000", true, false, nil},
		{"wrong request", "submit_unknown", "unknown", "other", "0", false, false, ErrEvidence},
		{"negative net", "submit_unknown", "unknown", call.request, "2", false, false, ErrEvidence},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var steps []storeStep
			if tc.want == nil {
				steps = workerBillingRead(tc.status, tc.callStatus, nil, "0.000000")
			}
			if tc.audit {
				steps = append(steps, rowStep("SELECT EXISTS", false), writeStep("UPDATE public.unconfirmed_submission_checks"))
			}
			if tc.ageCheck {
				steps = append(steps, rowStep("submitted_at <= statement_timestamp()-interval '10 minutes'", false))
			}
			tx := &storeTx{t: t, steps: steps}
			e := PostpayEvidence{Source: "upstream_log", UpstreamEventID: tc.eventID, ConsumeRaw: "1", RefundRaw: tc.refund}
			err := (repository{tx: tx}).applyWorkerBill(t.Context(), call, dispatchRecord{Status: tc.status}, models.AICostUSDPricing{}, e)
			if !errors.Is(err, tc.want) || len(tx.steps) != 0 {
				t.Fatalf("got %v, want %v, remaining steps %d", err, tc.want, len(tx.steps))
			}
		})
	}
}

func TestPendingWorkerPostsFreshNetNotFrozenAmount(t *testing.T) {
	call := unconfirmedLedgerCall{job: testJob, call: testCall, owner: testUser, request: "upstream-request"}
	old := "2.000000"
	d := dispatchRecord{Status: string(SettlementPending), Observation: []byte(`{"Usage":{"Images":1},"Reference":"verified-result"}`)}
	e := PostpayEvidence{Source: "upstream_log", UpstreamEventID: call.request, ConsumeRaw: "1", RefundRaw: "0.75"}
	steps := append(workerBillingRead(d.Status, "succeeded", &old, "0.000000"), rowStep("SELECT EXISTS", false),
		writeStep("UPDATE public.unconfirmed_submission_checks"), writeStep("UPDATE public.upstream_calls SET consume_raw"),
		writeStep("INSERT INTO public.usage_records"), writeStep("SET due_points="))
	steps = append(steps, postpayWalletSteps("10.000000")...)
	steps = append(steps, writeStep("UPDATE public.api_keys"), writeStep("UPDATE public.wallets"),
		storeStep{sql: "INSERT INTO public.wallet_ledger", exec: func(args []any) (pgconn.CommandTag, error) {
			if args[4] != "-0.500000" {
				t.Fatalf("posted stale amount: %v", args)
			}
			return pgconn.NewCommandTag("INSERT 0 1"), nil
		}}, writeStep("SET user_charged_points="), storeStep{sql: "result_reference=NULLIF", exec: func(args []any) (pgconn.CommandTag, error) {
			if args[1] != string(Succeeded) || args[3] != "verified-result" {
				t.Fatalf("missing original verified result: %v", args)
			}
			return pgconn.NewCommandTag("UPDATE 1"), nil
		}})
	tx := &storeTx{t: t, steps: steps}
	if err := (repository{tx: tx}).applyWorkerBill(t.Context(), call, d, models.AICostUSDPricing{}, e); err != nil || len(tx.steps) != 0 {
		t.Fatalf("settlement: %v, remaining %d", err, len(tx.steps))
	}
}

func TestLateResultCanSettleAnUnpostedWorkerBill(t *testing.T) {
	due := "1.500000"
	req := postpayRequest()
	req.Evidence.Source, req.Evidence.UpstreamEventID = "upstream_log", "upstream-request"
	req.Evidence.ConsumeRaw, req.Evidence.RefundRaw = "1", "0.25"
	steps := append(workerBillingRead("submit_unknown", "unknown", &due, "0.000000"), rowStep("SELECT EXISTS", false),
		writeStep("UPDATE public.upstream_calls"), writeStep("ON CONFLICT (job_id,sequence_no) DO UPDATE"))
	steps = append(steps, postpayWalletSteps("10.000000")...)
	steps = append(steps, writeStep("UPDATE public.api_keys"), writeStep("UPDATE public.wallets"),
		writeStep("INSERT INTO public.wallet_ledger"), writeStep("SET user_charged_points="), writeStep("result_reference=NULLIF"))
	tx := &storeTx{t: t, steps: steps}
	got, err := (Store{}).SettlePostpayTx(t.Context(), tx, req)
	if err != nil || got.Status != Succeeded || got.Replayed || got.ChargedPoints.String() != due || len(tx.steps) != 0 {
		t.Fatalf("late settlement: %+v, %v, remaining %d", got, err, len(tx.steps))
	}
	if !strings.Contains(claimUnconfirmedLedgerSQL, "j.status='failed' AND j.error_code IN ('DELIVERY_DEADLINE_EXCEEDED','"+textStreamIncompleteCode+"')") {
		t.Fatal("undelivered text failures must remain claimable for billing")
	}
}

func TestTraceablePendingResultCannotReplayFrozenCustomerCharge(t *testing.T) {
	due := "1.500000"
	req := postpayRequest()
	req.Evidence.Source, req.Evidence.UpstreamEventID = "upstream_log", "upstream-request"
	req.Evidence.ConsumeRaw, req.Evidence.RefundRaw = "1", "0.25"
	tx := &storeTx{t: t, steps: append(workerBillingRead(string(SettlementPending), "succeeded", &due, "0.000000"),
		rowStep("u.usage_dimensions=", true))}
	got, err := (Store{}).SettlePostpayTx(t.Context(), tx, req)
	if err != nil || got.Status != SettlementPending || !got.Replayed || len(tx.steps) != 0 {
		t.Fatalf("pending result: %+v, %v, remaining %d", got, err, len(tx.steps))
	}
}
