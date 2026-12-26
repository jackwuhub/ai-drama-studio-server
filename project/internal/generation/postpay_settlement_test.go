package generation

import (
	"context"
	"errors"
	"testing"

	"ai-drama-studio-server/internal/models"
	"ai-drama-studio-server/internal/pricing"
	"ai-drama-studio-server/internal/wallet"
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
		rowStep("SELECT validated_parameters FROM public.generation_jobs", []byte(`{"count":2}`)),
	}
}

func postpayWalletSteps(available string) []storeStep {
	return []storeStep{
		writeStep("INSERT INTO public.wallets"),
		rowStep("FROM public.wallets", available, "9.000000"),
	}
}

func TestStreamingHoldAllowsNegativeBalanceForChargeAboveOnePoint(t *testing.T) {
	hold, _ := wallet.ParseAmount("1")
	charge, _ := wallet.ParseAmount("2")
	req := PostpaySettlementRequest{UserID: testUser, JobID: testJob, CallID: testCall}
	for _, available := range []string{"0.500000", "1.000000"} {
		steps := postpayWalletSteps(available)
		steps = append(steps, storeStep{sql: "UPDATE public.wallets", exec: func(args []any) (pgconn.CommandTag, error) {
			want := "-0.500000"
			if available == "1.000000" {
				want = "0.000000"
			}
			if args[1] != want || args[2] != "8.000000" {
				t.Fatalf("wrong wallet balance: %v", args)
			}
			return pgconn.NewCommandTag("UPDATE 1"), nil
		}}, storeStep{sql: "INSERT INTO public.wallet_ledger", exec: func(args []any) (pgconn.CommandTag, error) {
			if args[2] != "generation_charge" || args[4] != "-1.000000" || args[5] != "-1.000000" {
				t.Fatalf("wrong charge delta: %v", args)
			}
			return pgconn.NewCommandTag("INSERT 0 1"), nil
		}})
		tx := &storeTx{t: t, steps: steps}
		// This fixture's wallet has more reserved points from other jobs.
		err := postCustomerCharge(t.Context(), tx, req, postpayJob{}, hold, charge)
		if err != nil || len(tx.steps) != 0 {
			t.Fatalf("available=%s err=%v remaining=%d", available, err, len(tx.steps))
		}
	}
}

func TestStreamingHoldReleasesUnusedPoints(t *testing.T) {
	hold, _ := wallet.ParseAmount("1")
	charge, _ := wallet.ParseAmount("0.006661")
	steps := append(postpayWalletSteps("0.000000"), writeStep("UPDATE public.wallets"),
		storeStep{sql: "INSERT INTO public.wallet_ledger", exec: func(args []any) (pgconn.CommandTag, error) {
			if args[4] != "0.993339" || args[5] != "-1.000000" {
				t.Fatalf("wrong release delta: %v", args)
			}
			return pgconn.NewCommandTag("INSERT 0 1"), nil
		}})
	tx := &storeTx{t: t, steps: steps}
	err := postCustomerCharge(t.Context(), tx, PostpaySettlementRequest{UserID: testUser, JobID: testJob},
		postpayJob{}, hold, charge)
	if err != nil || len(tx.steps) != 0 {
		t.Fatalf("err=%v remaining=%d", err, len(tx.steps))
	}
}

func TestExplicitResponseBillingUsesFrozenRuleWithoutLedger(t *testing.T) {
	for _, source := range []string{"upstream_response", "upstream_log"} {
		req := postpayRequest()
		req.Usage = pricing.Usage{Requests: 1}
		req.Evidence = &PostpayEvidence{Source: source, ResultReference: "verified-result"}
		charged := "0.000000"
		steps := []storeStep{rowStep("FOR NO KEY UPDATE", testUser),
			rowStep("FOR UPDATE OF j,c", "running", "accepted", testKey, "", "request", []byte(`{"unit":"request","per_request":"2"}`), (*string)(nil), &charged,
				models.PriceSource{BillingMode: models.BillingResponseUsage, PriceMultiplier: "1"}, "0", "")}
		if source == "upstream_response" {
			steps = append(steps, writeStep("UPDATE public.upstream_calls"), writeStep("INSERT INTO public.usage_records"))
			steps = append(steps, postpayWalletSteps("0.500000")...)
			steps = append(steps, writeStep("UPDATE public.api_keys"), writeStep("UPDATE public.wallets"),
				storeStep{sql: "INSERT INTO public.wallet_ledger", exec: func(args []any) (pgconn.CommandTag, error) {
					if args[4] != "-2.000000" || args[5] != "0.000000" || args[6] != "-1.500000" {
						t.Fatalf("verified charge must overdraw available balance only: %v", args)
					}
					return pgconn.NewCommandTag("INSERT 1"), nil
				}}, writeStep("UPDATE public.usage_records"), writeStep("UPDATE public.generation_jobs"))
		}
		tx := &storeTx{t: t, steps: steps}
		result, err := (Store{}).SettlePostpayTx(t.Context(), tx, req)
		if source == "upstream_log" {
			if !errors.Is(err, ErrEvidence) {
				t.Fatalf("wrong evidence mode: %v", err)
			}
		} else if err != nil || result.ChargedPoints.String() != "2.000000" || result.Status != Succeeded {
			t.Fatalf("fixed pricing should post the verified charge without a provider ledger: %+v %v", result, err)
		}
		if len(tx.steps) != 0 {
			t.Fatalf("remaining SQL steps: %d", len(tx.steps))
		}
	}
}

func TestPostpayPersistsEvidenceBeforeDeferringCharge(t *testing.T) {
	{
		req := postpayRequest()
		steps := append(postpayReadSteps("running", "running", nil, "0.000000"),
			writeStep("UPDATE public.upstream_calls"), writeStep("INSERT INTO public.usage_records"))
		steps = append(steps, postpayWalletSteps("1.000000")...)
		steps = append(steps, storeStep{sql: "consumed_points+reserved_points+", exec: func([]any) (pgconn.CommandTag, error) {
			return pgconn.NewCommandTag("UPDATE 0"), nil
		}})
		steps = append(steps, storeStep{sql: "UPDATE public.generation_jobs", exec: func(args []any) (pgconn.CommandTag, error) {
			if args[1] != string(SettlementPending) || args[2] != "2.500002" || args[3] != req.Evidence.ResultReference {
				t.Fatalf("pending evidence was not saved: %v", args)
			}
			return pgconn.NewCommandTag("UPDATE 1"), nil
		}})
		tx := &storeTx{t: t, steps: steps}
		got, err := (Store{}).SettlePostpayTx(context.Background(), tx, req)
		if err != nil || got.Status != SettlementPending || got.DuePoints.String() != "2.500002" || got.ChargedPoints.Sign() != 0 || len(tx.steps) != 0 {
			t.Fatalf("limited by Key: got %+v, err=%v, remaining steps=%d", got, err, len(tx.steps))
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

func TestLegacyFixedFeeSettlementConsumesHoldAndReplays(t *testing.T) {
	const held = "2.000001"
	const zero = "0.000000"
	req := postpayRequest()
	req.Usage = pricing.Usage{Requests: 1}
	read := func(status string, due *string, charged, hold string) []storeStep {
		return []storeStep{
			rowStep("FOR NO KEY UPDATE", testUser),
			rowStep("OR COALESCE(p.billing_unit,", status, status, testKey, "upstream-request", "request",
				[]byte(`{"unit":"request","per_request":"2.000001"}`), due, &charged, models.PriceSource{}, hold, ""),
		}
	}
	steps := append(read("running", (*string)(nil), zero, held), writeStep("UPDATE public.upstream_calls"), writeStep("INSERT INTO public.usage_records"))
	steps = append(steps, writeStep("INSERT INTO public.wallets"), rowStep("FROM public.wallets", zero, held),
		writeStep("UPDATE public.api_keys"), writeStep("UPDATE public.wallets"),
		storeStep{sql: "INSERT INTO public.wallet_ledger", exec: func(args []any) (pgconn.CommandTag, error) {
			if args[2] != "generation_charge" || args[3] != testJob || args[4] != zero || args[5] != "-"+held || args[6] != zero || args[7] != zero {
				t.Fatalf("wrong held charge: %v", args)
			}
			return pgconn.NewCommandTag("INSERT 1"), nil
		}}, writeStep("UPDATE public.usage_records"), writeStep("UPDATE public.generation_jobs"))
	tx := &storeTx{t: t, steps: steps}
	got, err := (Store{}).SettlePostpayTx(t.Context(), tx, req)
	if err != nil || got.Status != Succeeded || got.ChargedPoints.String() != held || got.Replayed || len(tx.steps) != 0 {
		t.Fatalf("initial settlement: got %+v err=%v remaining=%d", got, err, len(tx.steps))
	}
	due := held
	tx.steps = append(read("succeeded", &due, held, zero), rowStep("u.usage_dimensions=", true))
	got, err = (Store{}).SettlePostpayTx(t.Context(), tx, req)
	if err != nil || got.Status != Succeeded || !got.Replayed || got.ChargedPoints.String() != held || len(tx.steps) != 0 {
		t.Fatalf("replay: got %+v err=%v remaining=%d", got, err, len(tx.steps))
	}
}

func TestDefinitiveFailureReleasesPostpayHoldOnce(t *testing.T) {
	locks := []storeStep{rowStep("FOR NO KEY UPDATE OF u", testUser), rowStep("FOR UPDATE", "2.000000")}
	steps := append(locks, writeStep("UPDATE public.upstream_calls"), rowStep("SELECT xiaoxiao_statement_quota_per_cny", false))
	steps = append(steps, postpayWalletSteps("-1.000000")...)
	steps = append(steps, writeStep("UPDATE public.wallets"), storeStep{sql: "INSERT INTO public.wallet_ledger", exec: func(args []any) (pgconn.CommandTag, error) {
		if args[2] != "generation_release" || args[3] != testJob || args[4] != "2.000000" || args[5] != "-2.000000" || args[6] != "1.000000" || args[7] != "7.000000" {
			t.Fatalf("wrong ledger posting: %v", args)
		}
		return pgconn.NewCommandTag("INSERT 0 1"), nil
	}}, storeStep{sql: "error_code=$2", exec: func(args []any) (pgconn.CommandTag, error) {
		if len(args) != 2 || args[0] != testJob || args[1] != "insufficient_quota" {
			t.Fatalf("wrong failure code: %v", args)
		}
		return pgconn.NewCommandTag("UPDATE 1"), nil
	}})
	tx := &storeTx{t: t, steps: steps}
	r := repository{tx: tx}
	d := dispatchRecord{JobID: testJob, CallID: testCall}
	failed, err := r.markDispatchFailed(context.Background(), d, upstreamFailureCode("failed", "insufficient_quota"))
	if err != nil || !failed || len(tx.steps) != 0 {
		t.Fatalf("failure: changed=%t err=%v remaining steps=%d", failed, err, len(tx.steps))
	}

	tx.steps = []storeStep{rowStep("FOR NO KEY UPDATE OF u", testUser), rowStep("FOR UPDATE", "0.000000"),
		{sql: "UPDATE public.upstream_calls", exec: func([]any) (pgconn.CommandTag, error) { return pgconn.NewCommandTag("UPDATE 0"), nil }}}
	failed, err = r.markDispatchFailed(context.Background(), d, upstreamFailureCode("failed", "insufficient_quota"))
	if err != nil || failed || len(tx.steps) != 0 {
		t.Fatalf("failure replay: changed=%t err=%v remaining steps=%d", failed, err, len(tx.steps))
	}
}

func TestUpstreamFailureCodeDiscardsUnknownData(t *testing.T) {
	for _, tc := range []struct{ status, code, want string }{
		{"failed", "private-provider-detail", "UPSTREAM_FAILED"},
		{"CONTENT_FILTER", "", "content_filter"},
		{"canceled", "", "upstream_cancelled"},
		{"rejected", "invalid_parameter", "invalid_parameter"},
	} {
		if got := upstreamFailureCode(tc.status, tc.code); got != tc.want {
			t.Errorf("failure code for %q = %q, want %q", tc.status, got, tc.want)
		}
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
