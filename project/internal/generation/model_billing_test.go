package generation

import (
	"errors"
	"testing"
	"time"

	"ai-drama-studio-server/internal/apikey"
	"ai-drama-studio-server/internal/models"
	"ai-drama-studio-server/internal/pricing"
	"ai-drama-studio-server/internal/wallet"
	"github.com/jackc/pgx/v5/pgconn"
)

const (
	videoBillingRule = `{"unit":"second","per_second":"0.207577"}`
	videoQuotedHold  = "1.037885"
)

func videoBillingSource() models.PriceSource {
	return models.PriceSource{
		PriceMultiplier: "1",
		AICostBilling:   &models.AICostBilling{Group: "estimate", MarkupPercent: "20.125", PointsPerUSD: "7.2"},
	}
}

func TestPostpayVideoHoldsQuotedSeconds(t *testing.T) {
	const modelID, capability = "reviewed-video", "video_generation"
	const parameters = `{"count":5}`
	const maxPoints = "1.245462"
	now := time.Date(2026, 12, 15, 0, 0, 0, 0, time.UTC)
	constraints := []byte(`{"quote_contract":{"fixed_maximum":6,"platform_maximum":6,"parameters":{"count":{"minimum":1,"maximum":6}}}}`)
	contract := pricing.Contract{ID: testReview, Reviewed: true, TestPassed: true, Unit: pricing.Second, FixedMaximum: 6,
		PlatformMaximum: 6, ReviewMaxPoints: maxPoints, AllowedParameters: map[string]pricing.ParameterSpec{"count": {Minimum: 1, Maximum: 6}}}
	price := pricing.Version{ID: testPrice, OfferingID: testOffering, Rule: pricing.Rule{Unit: pricing.Second, PerSecond: "0.207577"}}
	bounds, err := pricing.DeriveBounds(contract, price, []byte(parameters))
	if err != nil {
		t.Fatal(err)
	}
	req := PostpayRequest{ReserveRequest: storeRequest(), ModelID: modelID, Capability: capability, Endpoint: "video"}
	req.RequestParameters = []byte(parameters)
	for _, tc := range []struct {
		available string
		wantErr   error
	}{
		{videoQuotedHold, nil},
		{"1.037884", wallet.ErrInsufficientPoints},
	} {
		t.Run(tc.available, func(t *testing.T) {
			steps := append(initialStoreSteps(),
				admissionSchemaStep(false, false, true),
				rowStep("public.model_offerings", testOffering),
				rowStep("public.user_activation_entitlements", now),
				rowStep("FROM public.quotes", testOffering, testPrice, videoQuotedHold, maxPoints, now.Add(time.Minute), false),
				activationSchemaStep(false),
				rowStep("FOR SHARE OF p", testOffering, modelID, "Reviewed video", "", capability, []byte(parameters),
					"second", "0.207577 points per second", maxPoints, testReview, constraints, testPrice, 1, now.Add(-time.Minute), (*time.Time)(nil), []byte(videoBillingRule)),
				rowStep("JOIN public.quote_usage_evidence", []byte(`{"seconds":5}`), []byte(`{"seconds":6}`), []byte(parameters), bounds.Fingerprint),
				rowStep("WITH eligible AS", "upstream-video", testReview, "scope", constraints, maxPoints, []byte(`{}`), videoBillingSource()),
				walletFundingStep(t, videoQuotedHold, tc.available),
			)
			if tc.wantErr == nil {
				steps = append(steps, writeStep("UPDATE public.quotes"), rowStep("INSERT INTO public.generation_jobs", testJob), rowStep("INSERT INTO public.upstream_calls", testCall))
				steps = append(steps, postpayWalletSteps(tc.available)...)
				steps = append(steps, writeStep("UPDATE public.wallets"), storeStep{sql: "INSERT INTO public.wallet_ledger", exec: func(args []any) (pgconn.CommandTag, error) {
					if args[2] != "generation_reserve" || args[3] != testJob || args[4] != "-"+videoQuotedHold || args[5] != videoQuotedHold || args[6] != "0.000000" {
						t.Fatalf("unexpected video hold: %v", args)
					}
					return pgconn.NewCommandTag("INSERT 0 1"), nil
				}})
			}
			tx := &storeTx{t: t, steps: steps}
			job, err := (Store{}).AdmitPostpayTx(t.Context(), tx, req)
			if !errors.Is(err, tc.wantErr) || len(tx.steps) != 0 || (err == nil && (job.JobID != testJob || job.QuotedUsage != (pricing.Usage{Seconds: 5}))) {
				t.Fatalf("job = %+v, error = %v, remaining steps = %d", job, err, len(tx.steps))
			}
		})
	}
}

func TestPostpayVideoOmittedSecondsUsesVerifiedMaximumBeforeIntent(t *testing.T) {
	const capability = "video_generation"
	const maxPoints = "1.245462"
	now := time.Now().UTC()
	constraints := []byte(`{"quote_contract":{"fixed_maximum":6,"platform_maximum":6,"request_seconds":true,"optional_seconds":true,"parameters":{"count":{"minimum":1,"maximum":6,"optional":true}}}}`)
	contract := pricing.Contract{ID: testActivation, Configured: true, Unit: pricing.Second, RequestSeconds: true, OptionalSeconds: true,
		FixedMaximum: 6, PlatformMaximum: 6, ReviewMaxPoints: maxPoints, AllowedParameters: map[string]pricing.ParameterSpec{"count": {Minimum: 1, Maximum: 6, Optional: true}}}
	price := pricing.Version{ID: testPrice, OfferingID: testOffering, Rule: pricing.Rule{Unit: pricing.Second, PerSecond: "0.207577"}}
	req := PostpayRequest{ReserveRequest: storeRequest(), ModelID: "configured-video", Capability: capability, Endpoint: capability}
	bounds, err := pricing.DeriveBounds(contract, price, req.RequestParameters)
	if err != nil || bounds.Expected.Seconds != 0 || bounds.Maximum.Seconds != 6 {
		t.Fatalf("unverified omitted duration: %+v %v", bounds, err)
	}
	for _, tc := range []struct {
		name string
		key  bool
		want error
	}{
		{"funded", false, nil}, {"Key exceeded", true, apikey.ErrLimit}, {"wallet below reserve", false, wallet.ErrInsufficientPoints},
	} {
		t.Run(tc.name, func(t *testing.T) {
			req := req
			if tc.key {
				req.KeyID = testKey
			}
			activation := func() storeStep {
				return activationStep(now, capability, capability, maxPoints, constraints, []byte(videoBillingRule))
			}
			steps := append(initialStoreSteps(), admissionSchemaStep(true, false, true), rowStep("public.model_offerings", testOffering),
				admissionTimeStep(req.KeyID, now), activation(),
				rowStep("FROM public.quotes", testOffering, testPrice, "0", maxPoints, now.Add(time.Minute), false), activationSchemaStep(true), activation(),
				rowStep("e.activation_id=$2::uuid", []byte(`{"seconds":0}`), []byte(`{"seconds":6}`), []byte(req.RequestParameters), bounds.Fingerprint))
			if tc.key {
				gate := rowStep("k.model_access_mode", false)
				gate.queryArgs = func(args []any) {
					if args[3] != maxPoints {
						t.Fatalf("Key gate expected maximum reserve, got %v", args)
					}
				}
				steps = append(steps, lockKeyForAdmissionStep(), gate)
			} else if tc.want != nil {
				steps = append(steps, walletFundingStep(t, maxPoints, "1.245461"))
			} else {
				intent := rowStep("INSERT INTO public.generation_jobs", testJob)
				intent.queryArgs = func(args []any) {
					if args[9] != maxPoints || args[10] != maxPoints {
						t.Fatalf("intent must use the same reserve and not invent duration: %v", args)
					}
				}
				steps = append(steps, walletFundingStep(t, maxPoints, maxPoints), writeStep("UPDATE public.quotes"), intent,
					rowStep("dispatch_activation_id", testCall))
				steps = append(steps, postpayWalletSteps(maxPoints)...)
				steps = append(steps, writeStep("UPDATE public.wallets"), writeStep("INSERT INTO public.wallet_ledger"))
			}
			tx := &storeTx{t: t, steps: steps}
			job, err := (Store{}).AdmitPostpayTx(t.Context(), tx, req)
			if !errors.Is(err, tc.want) || len(tx.steps) != 0 || job.QuotedUsage.Seconds != 0 || (job.CallID != "") != (tc.want == nil) {
				t.Fatalf("job=%+v err=%v want=%v steps=%d", job, err, tc.want, len(tx.steps))
			}
		})
	}
}

func videoSettlementReads(source models.PriceSource) []storeStep {
	zero := "0.000000"
	return []storeStep{
		rowStep("FOR NO KEY UPDATE", testUser),
		rowStep("FOR UPDATE OF j,c", "running", "running", "", "upstream-request", "second", []byte(videoBillingRule), (*string)(nil), &zero, source, videoQuotedHold, "execution"),
	}
}

func videoSettlementRequest() PostpaySettlementRequest {
	return PostpaySettlementRequest{UserID: testUser, JobID: testJob, CallID: testCall,
		Evidence: &PostpayEvidence{Source: "upstream_log", UpstreamEventID: "upstream-request", ResultReference: "verified-video",
			ConsumeRaw: "0.123456989012", RefundRaw: "0.023456799001"}}
}

func TestAiCostSettlementUsesEachVersionsFrozenRate(t *testing.T) {
	for _, tc := range []struct{ rate, want string }{{"1", "0.120000"}, {"7.2", "0.864000"}} {
		source := videoBillingSource()
		source.AICostBilling.PointsPerUSD, source.AICostBilling.MarkupPercent = tc.rate, "20"
		job := postpayJob{requestID: "upstream-request", priceSource: source}
		evidence := PostpayEvidence{Source: "upstream_log", UpstreamEventID: job.requestID, ConsumeRaw: "0.11", RefundRaw: "0.01"}
		got, err := ledgerCharge(job, evidence)
		if err != nil || got.String() != tc.want {
			t.Fatalf("locked rate %s: got %s, %v; want %s", tc.rate, got.String(), err, tc.want)
		}
	}
}

func TestPostpayVideoUsesLockedMarkupAndReturnsUnusedHold(t *testing.T) {
	req := videoSettlementRequest()
	// (0.123456989012 - 0.023456799001) * 1.20125 * 7.2 truncates to 0.864901.
	const charge = "0.864901"
	steps := append(videoSettlementReads(videoBillingSource()), storeStep{sql: "UPDATE public.upstream_calls", exec: func(args []any) (pgconn.CommandTag, error) {
		if args[1] != req.Evidence.ConsumeRaw || args[2] != req.Evidence.RefundRaw || args[3] != "matched" {
			t.Fatalf("unexpected settlement evidence: %v", args)
		}
		return pgconn.NewCommandTag("UPDATE 1"), nil
	}}, writeStep("INSERT INTO public.usage_records"))
	steps = append(steps, postpayWalletSteps("3.000000")...)
	steps = append(steps, writeStep("UPDATE public.wallets"), storeStep{sql: "INSERT INTO public.wallet_ledger", exec: func(args []any) (pgconn.CommandTag, error) {
		if args[2] != "generation_charge" || args[3] != testJob || args[4] != "0.172984" || args[5] != "-"+videoQuotedHold || args[6] != "3.172984" || args[7] != "7.962115" {
			t.Fatalf("unexpected settlement ledger: %v", args)
		}
		return pgconn.NewCommandTag("INSERT 0 1"), nil
	}}, writeStep("UPDATE public.usage_records"), writeStep("UPDATE public.generation_jobs"))
	tx := &storeTx{t: t, steps: steps}
	got, err := (Store{}).SettlePostpayTx(t.Context(), tx, req)
	if err != nil || got.Status != Succeeded || got.DuePoints.String() != charge || got.ChargedPoints.String() != charge || got.Replayed || len(tx.steps) != 0 {
		t.Fatalf("settlement = %+v, error = %v, remaining steps = %d", got, err, len(tx.steps))
	}
}

func TestPostpayActualChargeCanMakeWalletNegative(t *testing.T) {
	req := videoSettlementRequest()
	req.Evidence.ConsumeRaw, req.Evidence.RefundRaw = "1.000000", "0.000000"
	steps := append(videoSettlementReads(videoBillingSource()), writeStep("UPDATE public.upstream_calls"), writeStep("INSERT INTO public.usage_records"))
	steps = append(steps, postpayWalletSteps("0.100000")...)
	steps = append(steps, writeStep("UPDATE public.wallets"), storeStep{sql: "INSERT INTO public.wallet_ledger", exec: func(args []any) (pgconn.CommandTag, error) {
		if args[2] != "generation_charge" || args[5] != "-"+videoQuotedHold || args[6] != "-7.511115" {
			t.Fatalf("unexpected settlement ledger: %v", args)
		}
		return pgconn.NewCommandTag("INSERT 0 1"), nil
	}}, writeStep("UPDATE public.usage_records"), writeStep("UPDATE public.generation_jobs"))
	tx := &storeTx{t: t, steps: steps}
	got, err := (Store{}).SettlePostpayTx(t.Context(), tx, req)
	if err != nil || got.Status != Succeeded || got.ChargedPoints.String() != "8.649000" || len(tx.steps) != 0 {
		t.Fatalf("settlement = %+v, error = %v, remaining steps = %d", got, err, len(tx.steps))
	}
}

func TestLedgerSettlementRejectsInvalidEvidenceOrLockedRateBeforePosting(t *testing.T) {
	for _, tc := range []struct {
		name   string
		mutate func(*PostpayEvidence, *models.AICostBilling)
		want   error
	}{
		{"wrong source", func(e *PostpayEvidence, _ *models.AICostBilling) { e.Source = "upstream_response" }, ErrEvidence},
		{"different request", func(e *PostpayEvidence, _ *models.AICostBilling) { e.UpstreamEventID = "other-request" }, ErrEvidence},
		{"refund exceeds consumption", func(e *PostpayEvidence, _ *models.AICostBilling) { e.RefundRaw = "0.2" }, ErrEvidence},
		{"invalid markup", func(_ *PostpayEvidence, b *models.AICostBilling) { b.MarkupPercent = "-1" }, pricing.ErrRule},
		{"zero conversion rate", func(_ *PostpayEvidence, b *models.AICostBilling) { b.PointsPerUSD = "0" }, pricing.ErrRule},
	} {
		t.Run(tc.name, func(t *testing.T) {
			req, source := videoSettlementRequest(), videoBillingSource()
			tc.mutate(req.Evidence, source.AICostBilling)
			tx := &storeTx{t: t, steps: videoSettlementReads(source)}
			if _, err := (Store{}).SettlePostpayTx(t.Context(), tx, req); !errors.Is(err, tc.want) || len(tx.steps) != 0 {
				t.Fatalf("error = %v, want %v, remaining steps = %d", err, tc.want, len(tx.steps))
			}
		})
	}
}
