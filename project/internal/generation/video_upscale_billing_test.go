package generation

import (
	"encoding/json"
	"errors"
	"testing"
	"time"

	"ai-drama-studio-server/internal/aicost"
	"ai-drama-studio-server/internal/models"
	"ai-drama-studio-server/internal/pricing"
	"ai-drama-studio-server/internal/wallet"
	"github.com/jackc/pgx/v5/pgconn"
)

const (
	upscaleModelFixture       = "火山-超分-720p"
	upscaleScopeFixture       = "primary-token"
	upscaleParamsFixture      = `{"fps":30,"resolution":"720p"}`
	upscaleConstraintsFixture = `{"video_upscale":"720p","media_input_transport":"url","raw_video_sources":{"videos":1},"aicost_billing":{"group":"execution","quota_per_usd":500000}}`
	upscaleCatalogFixture     = `{"model_name":"火山-超分-720p","model_type":"video","quota_type":1,"model_price":0.05,"video_billing_unit":"second","enable_groups":["execution"],"group_ratios":{"execution":1}}`
)

func upscaleRequest(t *testing.T) PostpayRequest {
	t.Helper()
	_, req, err := prepareGeneration(SubmitRequest{UserID: testUser, KeyID: testKey, ModelID: upscaleModelFixture,
		Capability: "video_generation", IdempotencyKey: "upscale-1", Body: json.RawMessage(upscaleParamsFixture),
		rawMedia: RawVideo, autoQuote: true, videoFiles: []aicost.VideoUpload{{Field: "videos", ContentType: "video/mp4", Data: []byte{1, 2, 3}}}})
	if err != nil || req.autoQuote || req.videoUpscale != "720p" || string(req.RequestParameters) != upscaleParamsFixture {
		t.Fatalf("unexpected admission %+v: %v", req, err)
	}
	return req
}

func TestUpscaleAdmitsWithoutQuoteOrHoldAndEnforcesFunding(t *testing.T) {
	for _, tc := range []struct {
		name        string
		constraints string
		balance     string
		wantErr     error
	}{
		{"upscale", upscaleConstraintsFixture, "0.000001", nil},
		{"nonpositive balance", upscaleConstraintsFixture, "0", wallet.ErrInsufficientPoints},
		{"no frozen marker", `{}`, "0.000001", ErrAdmission},
	} {
		t.Run(tc.name, func(t *testing.T) {
			req := upscaleRequest(t)
			now := time.Now().UTC()
			activation := activationStep(now, req.Capability, req.Endpoint, "", []byte(tc.constraints), []byte(videoBillingRule))
			activation.row.values[3] = upscaleScopeFixture
			activation.row.values[4] = upscaleModelFixture
			activation.row.values[7] = []byte(upscaleCatalogFixture)
			steps := append(initialStoreSteps(), rowStep("public.schema_migrations", true), rowStep("public.model_offerings", testOffering),
				admissionTimeStep(req.KeyID, now), activationSchemaStep(true), activation)
			if tc.constraints == upscaleConstraintsFixture {
				key := rowStep("ELSE COALESCE(q.max_points,r.max_points,ac.max_points", true)
				key.queryArgs = func(args []any) {
					if args[0] != testKey || args[2] != testOffering || args[3] != "" {
						t.Fatalf("Key gate invented a ceiling or widened scope: %v", args)
					}
				}
				steps = append(steps, activationSchemaStep(true), lockKeyForAdmissionStep(), key, walletFundingStep(t, "0", tc.balance))
			}
			if tc.wantErr == nil {
				intent := rowStep("INSERT INTO public.generation_jobs", testJob)
				intent.queryArgs = func(args []any) {
					if args[2] != "" || args[9] != "0" || args[10] != "0.000000" || string(args[8].(json.RawMessage)) != upscaleParamsFixture {
						t.Fatalf("unexpected persisted quote, hold, or request data: %v", args)
					}
				}
				steps = append(steps, intent, rowStep("dispatch_activation_id", testCall))
			}
			tx := &storeTx{t: t, steps: steps}
			job, err := (Store{}).AdmitPostpayTx(t.Context(), tx, req)
			if !errors.Is(err, tc.wantErr) || len(tx.steps) != 0 || tc.wantErr == nil &&
				(job.CallID != testCall || job.activationID != testActivation || job.Price.Rule.Unit != pricing.Second || string(job.rawParameters) != upscaleParamsFixture) {
				t.Fatalf("job=%+v err=%v remaining=%d", job, err, len(tx.steps))
			}
		})
	}
}

func TestUpscaleReplayRequiresMatchingUnquotedRequest(t *testing.T) {
	for _, tc := range []struct{ quote, key, settings string }{
		{"", testKey, upscaleParamsFixture}, {testQuote, testKey, upscaleParamsFixture}, {"", testOffering, upscaleParamsFixture},
		{"", testKey, `{"fps":60,"resolution":"720p"}`},
	} {
		req := upscaleRequest(t)
		tx := &storeTx{t: t, steps: []storeStep{rowStep("FOR NO KEY UPDATE", true), rowStep("COALESCE(j.quote_id",
			testJob, "", testCall, req.RequestFingerprint, tc.quote, tc.key, tc.settings == upscaleParamsFixture)}}
		job, err := (Store{}).AdmitPostpayTx(t.Context(), tx, req)
		valid := tc.quote == "" && tc.key == testKey && tc.settings == upscaleParamsFixture
		if valid && (err != nil || !job.Replayed) || !valid && !errors.Is(err, ErrStoreConflict) || len(tx.steps) != 0 {
			t.Fatalf("replay: %+v err=%v", job, err)
		}
	}
}

func TestUpscaleCompletionDoesNotInventUsageSeconds(t *testing.T) {
	d := dispatchRecord{Model: upscaleModelFixture, Capability: "video_generation", TaskID: "task-id", Scope: upscaleScopeFixture,
		Catalog: json.RawMessage(upscaleCatalogFixture), Constraints: json.RawMessage(upscaleConstraintsFixture),
		RequestParameters: json.RawMessage(upscaleParamsFixture), LedgerPriced: true}
	contract, p, err := readContract(d)
	if err != nil {
		t.Fatal(err)
	}
	o, err := videoCompletionObservation(d, contract, p.Unit())
	if err != nil || o.Reference != "aicost-video:task-id" || o.RequestedSeconds != 0 || o.Usage != (pricing.Usage{}) {
		t.Fatalf("bad source-based accounting: %+v %v", o, err)
	}
	if _, err := videoCompletionObservation(d, dispatchContract{}, p.Unit()); !errors.Is(err, ErrReconciliation) {
		t.Fatal("ordinary second billing accepted missing duration")
	}
	d.Model = "ordinary-video"
	if _, _, err := readContract(d); !errors.Is(err, ErrAdmission) {
		t.Fatal("ordinary video accepted the exact-model upscale contract")
	}
}

func TestUpscaleNoHoldPostpayUsesNetLedgerAmount(t *testing.T) {
	const zero = "0.000000"
	charged := zero
	source := models.PriceSource{PriceMultiplier: "2.5", AICostBilling: &models.AICostBilling{PointsPerUSD: "2"}}
	steps := []storeStep{
		rowStep("FOR NO KEY UPDATE", testUser),
		rowStep("FOR UPDATE OF j,c", "running", "running", "", "upstream-request", "second", []byte(videoBillingRule),
			(*string)(nil), &charged, source, zero, "execution"),
		writeStep("UPDATE public.upstream_calls"), writeStep("INSERT INTO public.usage_records"),
	}
	steps = append(steps, postpayWalletSteps("1.000000")...)
	steps = append(steps, writeStep("UPDATE public.wallets"), storeStep{sql: "INSERT INTO public.wallet_ledger", exec: func(args []any) (pgconn.CommandTag, error) {
		if args[2] != "generation_charge" || args[4] != "-4.500000" || args[5] != zero || args[6] != "-3.500000" {
			t.Fatalf("expected actual debt without any reserved balance movement: %v", args)
		}
		return pgconn.NewCommandTag("INSERT 0 1"), nil
	}}, writeStep("UPDATE public.usage_records"), writeStep("UPDATE public.generation_jobs"))
	tx := &storeTx{t: t, steps: steps}
	got, err := (Store{}).SettlePostpayTx(t.Context(), tx, PostpaySettlementRequest{UserID: testUser, JobID: testJob, CallID: testCall,
		Evidence: &PostpayEvidence{Source: "upstream_log", UpstreamEventID: "upstream-request", ConsumeRaw: "1", RefundRaw: "0.1"}})
	if err != nil || got.Status != Succeeded || got.ChargedPoints.String() != "4.500000" || len(tx.steps) != 0 {
		t.Fatalf("got %+v err=%v remaining=%d", got, err, len(tx.steps))
	}
}
