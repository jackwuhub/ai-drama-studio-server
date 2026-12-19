package generation

import (
	"context"
	"errors"
	"testing"

	"ai-drama-studio-server/internal/models"
	"ai-drama-studio-server/internal/pricing"
	"github.com/jackc/pgx/v5/pgconn"
)

const postpayTestRule = `{"unit":"image","per_image":"1.250001"}`

func postpayRequest() PostpaySettlementRequest {
	return PostpaySettlementRequest{
		UserID: testUser, JobID: testJob, CallID: testCall, Usage: pricing.Usage{Images: 2},
		Evidence: &PostpayEvidence{ResultReference: "verified-result", ConsumeRaw: "3.123456789"},
	}
}

func postpayReadSteps(status, callStatus string, due *string, charged string) []storeStep {
	return []storeStep{
		rowStep("FOR NO KEY UPDATE", testUser),
		rowStep("FOR UPDATE OF j,c", status, callStatus, testKey, "upstream-request", "image", []byte(postpayTestRule), due, &charged, models.PriceSource{}, "0.000000", ""),
	}
}

func postpayWalletSteps(available string) []storeStep {
	return []storeStep{
		writeStep("INSERT INTO public.wallets"),
		rowStep("FROM public.wallets", available, "9.000000"),
	}
}

func TestPostpayPersistsEvidenceBeforeDeferringCharge(t *testing.T) {
	for _, limitedByKey := range []bool{false, true} {
		req := postpayRequest()
		steps := append(postpayReadSteps("running", "running", nil, "0.000000"),
			writeStep("UPDATE public.upstream_calls"), writeStep("INSERT INTO public.usage_records"))
		if limitedByKey {
			steps = append(steps, postpayWalletSteps("10.000000")...)
			steps = append(steps, storeStep{sql: "consumed_points+reserved_points+", exec: func([]any) (pgconn.CommandTag, error) {
				return pgconn.NewCommandTag("UPDATE 0"), nil
			}})
		} else {
			steps = append(steps, postpayWalletSteps("1.000000")...)
		}
		steps = append(steps, storeStep{sql: "UPDATE public.generation_jobs", exec: func(args []any) (pgconn.CommandTag, error) {
			if args[1] != string(SettlementPending) || args[2] != "2.500002" || args[3] != req.Evidence.ResultReference {
				t.Fatalf("pending evidence was not saved: %v", args)
			}
			return pgconn.NewCommandTag("UPDATE 1"), nil
		}})
		tx := &storeTx{t: t, steps: steps}
		got, err := (Store{}).SettlePostpayTx(context.Background(), tx, req)
		if err != nil || got.Status != SettlementPending || got.DuePoints.String() != "2.500002" || got.ChargedPoints.Sign() != 0 || len(tx.steps) != 0 {
			t.Fatalf("limited by Key %t: got %+v, err=%v, remaining steps=%d", limitedByKey, got, err, len(tx.steps))
		}
	}
}

func TestPostpayRetryChargesByJobAndReplaysWithoutPosting(t *testing.T) {
	req := postpayRequest()
	due := "2.500002"
	steps := append(postpayReadSteps("settlement_pending", "succeeded", &due, "0.000000"),
		rowStep("u.usage_dimensions=", true))
	steps = append(steps, postpayWalletSteps("10.000000")...)
	steps = append(steps, writeStep("UPDATE public.api_keys"), writeStep("UPDATE public.wallets"),
		storeStep{sql: "INSERT INTO public.wallet_ledger", exec: func(args []any) (pgconn.CommandTag, error) {
			if args[2] != "generation_charge" || args[3] != testJob || args[4] != "-2.500002" || args[5] != "0.000000" || args[7] != "9.000000" {
				t.Fatalf("wrong ledger posting: %v", args)
			}
			return pgconn.NewCommandTag("INSERT 0 1"), nil
		}}, writeStep("UPDATE public.usage_records"), writeStep("UPDATE public.generation_jobs"))
	tx := &storeTx{t: t, steps: steps}
	got, err := (Store{}).SettlePostpayTx(context.Background(), tx, req)
	if err != nil || got.Status != Succeeded || got.ChargedPoints.String() != due || got.Replayed || len(tx.steps) != 0 {
		t.Fatalf("retry: got %+v, err=%v, remaining steps=%d", got, err, len(tx.steps))
	}

	tx.steps = append(postpayReadSteps("succeeded", "succeeded", &due, due), rowStep("u.usage_dimensions=", true))
	got, err = (Store{}).SettlePostpayTx(context.Background(), tx, req)
	if err != nil || got.Status != Succeeded || got.ChargedPoints.String() != due || !got.Replayed || len(tx.steps) != 0 {
		t.Fatalf("replay: got %+v, err=%v, remaining steps=%d", got, err, len(tx.steps))
	}
}

func TestLedgerPostpayOverdraftReleasesHoldAndReplays(t *testing.T) {
	req := postpayRequest()
	req.Evidence.Source = "upstream_log"
	req.Evidence.UpstreamEventID = "upstream-request"
	req.Evidence.ConsumeRaw = "1.0000009"
	req.Evidence.RefundRaw = "0.1"
	due := "4.500004"
	read := func(status string, due *string, charged, hold string) []storeStep {
		return []storeStep{
			rowStep("FOR NO KEY UPDATE", testUser),
			rowStep("FOR UPDATE OF j,c", status, status, "", "upstream-request", "image", []byte(postpayTestRule), due, &charged,
				models.PriceSource{PriceMultiplier: "1", AICostBilling: &models.AICostBilling{Group: "estimate", PointsPerUSD: "2", ChannelMarkups: map[string]string{"estimate": "0", "execution": "150"}}}, hold, "execution"),
		}
	}
	steps := append(read("running", nil, "0.000000", "2.000000"), writeStep("UPDATE public.upstream_calls"), writeStep("INSERT INTO public.usage_records"))
	steps = append(steps, postpayWalletSteps("1.000000")...)
	steps = append(steps, writeStep("UPDATE public.wallets"), storeStep{sql: "INSERT INTO public.wallet_ledger", exec: func(args []any) (pgconn.CommandTag, error) {
		if args[2] != "generation_charge" || args[3] != testJob || args[4] != "-2.500004" || args[5] != "-2.000000" || args[6] != "-1.500004" || args[7] != "7.000000" {
			t.Fatalf("wrong ledger posting: %v", args)
		}
		return pgconn.NewCommandTag("INSERT 0 1"), nil
	}}, writeStep("UPDATE public.usage_records"), writeStep("UPDATE public.generation_jobs"))
	tx := &storeTx{t: t, steps: steps}
	got, err := (Store{}).SettlePostpayTx(context.Background(), tx, req)
	if err != nil || got.Status != Succeeded || got.ChargedPoints.String() != due || got.Replayed || len(tx.steps) != 0 {
		t.Fatalf("settlement: got %+v, err=%v, remaining steps=%d", got, err, len(tx.steps))
	}

	tx.steps = append(read("succeeded", &due, due, "0.000000"), rowStep("u.usage_dimensions=", true))
	got, err = (Store{}).SettlePostpayTx(context.Background(), tx, req)
	if err != nil || got.Status != Succeeded || got.ChargedPoints.String() != due || !got.Replayed || len(tx.steps) != 0 {
		t.Fatalf("replay: got %+v, err=%v, remaining steps=%d", got, err, len(tx.steps))
	}
}

func TestDefinitiveFailureReleasesPostpayHoldOnce(t *testing.T) {
	locks := []storeStep{rowStep("FOR NO KEY UPDATE OF u", testUser), rowStep("FOR UPDATE", "2.000000")}
	steps := append(locks, writeStep("UPDATE public.upstream_calls"))
	steps = append(steps, postpayWalletSteps("-1.000000")...)
	steps = append(steps, writeStep("UPDATE public.wallets"), storeStep{sql: "INSERT INTO public.wallet_ledger", exec: func(args []any) (pgconn.CommandTag, error) {
		if args[2] != "generation_release" || args[3] != testJob || args[4] != "2.000000" || args[5] != "-2.000000" || args[6] != "1.000000" || args[7] != "7.000000" {
			t.Fatalf("wrong ledger posting: %v", args)
		}
		return pgconn.NewCommandTag("INSERT 0 1"), nil
	}}, writeStep("UPDATE public.generation_jobs"))
	tx := &storeTx{t: t, steps: steps}
	r := repository{tx: tx}
	d := dispatchRecord{JobID: testJob, CallID: testCall}
	failed, err := r.markDispatchFailed(context.Background(), d)
	if err != nil || !failed || len(tx.steps) != 0 {
		t.Fatalf("failure: changed=%t err=%v remaining steps=%d", failed, err, len(tx.steps))
	}

	tx.steps = []storeStep{rowStep("FOR NO KEY UPDATE OF u", testUser), rowStep("FOR UPDATE", "0.000000"),
		{sql: "UPDATE public.upstream_calls", exec: func([]any) (pgconn.CommandTag, error) { return pgconn.NewCommandTag("UPDATE 0"), nil }}}
	failed, err = r.markDispatchFailed(context.Background(), d)
	if err != nil || failed || len(tx.steps) != 0 {
		t.Fatalf("failure replay: changed=%t err=%v remaining steps=%d", failed, err, len(tx.steps))
	}
}

func TestPostpayRejectsChangedEvidenceWithoutPosting(t *testing.T) {
	due := "2.500002"
	tx := &storeTx{t: t, steps: append(postpayReadSteps("settlement_pending", "succeeded", &due, "0.000000"),
		rowStep("u.usage_dimensions=", false))}
	if _, err := (Store{}).SettlePostpayTx(context.Background(), tx, postpayRequest()); !errors.Is(err, ErrStoreConflict) || len(tx.steps) != 0 {
		t.Fatalf("evidence conflict: err=%v, remaining steps=%d", err, len(tx.steps))
	}
}
