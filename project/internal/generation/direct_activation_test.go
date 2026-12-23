package generation

import (
	"encoding/json"
	"errors"
	"strings"
	"testing"
	"time"

	"ai-drama-studio-server/internal/apikey"
	"ai-drama-studio-server/internal/models"
	"ai-drama-studio-server/internal/pricing"
	"ai-drama-studio-server/internal/wallet"
	"github.com/jackc/pgx/v5/pgconn"
)

const testActivation = "aaaaaaaa-aaaa-4aaa-8aaa-aaaaaaaaaaaa"

func activationStep(now time.Time, capability, endpoint, maximum string, constraints, rule []byte) storeStep {
	return rowStep("public.current_model_activation_id", testActivation, capability, endpoint, "scope", "upstream", maximum,
		constraints, []byte(`{"model_name":"upstream"}`), rule, testPrice, testOffering, 1,
		now.Add(-time.Minute), (*time.Time)(nil), models.PriceSource{PriceMultiplier: "1"})
}

func TestActivationTieredIntentHasNoQuoteOrWalletHold(t *testing.T) {
	now := time.Now().UTC()
	for _, fits := range []bool{true, false} {
		req := PostpayRequest{ReserveRequest: storeRequest(), ModelID: "configured-text", Capability: "text", Endpoint: "chat"}
		req.QuoteID, req.KeyID = "", testKey
		keyCheck := rowStep("ELSE COALESCE(q.max_points,r.max_points,ac.max_points", fits)
		keyCheck.queryArgs = func(args []any) {
			if args[3] != "" {
				t.Fatalf("unbounded calls must not invent a Key ceiling: %v", args[3])
			}
		}
		steps := append(initialStoreSteps(), rowStep("public.schema_migrations", true), rowStep("public.model_offerings", testOffering),
			admissionTimeStep(req.KeyID, now), activationSchemaStep(true),
			activationStep(now, "text", "chat", "", []byte(`{"activation_max_output_tokens":4096}`), []byte(`{"unit":"tiered"}`)),
			activationSchemaStep(true), lockKeyForAdmissionStep(), keyCheck)
		if fits {
			intent := rowStep("INSERT INTO public.generation_jobs", testJob)
			intent.queryArgs = func(args []any) {
				if args[2] != "" || args[9] != "0" || args[10] != "0.000000" {
					t.Fatalf("unexpected quote/hold for ledger-only intent: %v", args)
				}
			}
			call := rowStep("dispatch_activation_id", testCall)
			call.queryArgs = func(args []any) {
				if args[4] != testActivation || args[2] != "upstream" {
					t.Fatalf("unexpected dispatch provenance: %v", args)
				}
			}
			steps = append(steps, walletFundingStep(t, "0", "0.000001"), intent, call)
		}
		tx := &storeTx{t: t, steps: steps}
		job, err := (Store{}).AdmitPostpayTx(t.Context(), tx, req)
		if fits && (err != nil || job.CallID != testCall || job.reviewID != "" || job.Price.Rule.Unit != pricing.Tiered) ||
			!fits && !errors.Is(err, apikey.ErrLimit) || len(tx.steps) != 0 {
			t.Fatalf("fits=%v job=%+v err=%v remaining=%d", fits, job, err, len(tx.steps))
		}
	}
}

func TestSingleConfigurationAdmissionPinsPriceAndKeepsDispatchEvidence(t *testing.T) {
	now := time.Now().UTC()
	req := PostpayRequest{ReserveRequest: storeRequest(), ModelID: "current-text", Capability: "text", Endpoint: "chat"}
	req.QuoteID, req.KeyID = "", testKey
	steps := append(initialStoreSteps(), rowStep("public.schema_migrations", true), rowStep("public.model_offerings", testOffering),
		admissionTimeStep(req.KeyID, now), activationSchemaStep(true), rowStep("to_regclass('public.model_current_configurations')", true),
		rowStep("FOR SHARE OF c", testActivation, "text", "chat", "scope", "upstream", "",
			[]byte(`{"activation_max_output_tokens":4096,"text_wire_protocol":"openai_chat"}`), []byte(`{"model_name":"upstream"}`), []byte(`{"unit":"tiered"}`),
			testOffering, 1, now.Add(-time.Minute), []byte(`{"provider":"aicost","price_multiplier":"1"}`), "tiered", true, testPrice, (*time.Time)(nil)),
		activationSchemaStep(true), lockKeyForAdmissionStep(), rowStep("model_billing_snapshot", true), walletFundingStep(t, "0", "0.000001"))
	intent := rowStep("FROM public.model_current_configurations c WHERE c.offering_id=$4 AND c.config_token=$5", testJob)
	intent.queryArgs = func(args []any) {
		if args[4] != testActivation || args[2] != "" || args[10] != "0.000000" || args[11] != testPrice {
			t.Errorf("unexpected snapshot admission: %v", args)
		}
	}
	steps = append(steps, intent, rowStep("request_fingerprint,dispatch_constraints,dispatch_pricing", testCall))
	tx := &storeTx{t: t, steps: steps}
	job, err := (Store{}).AdmitPostpayTx(t.Context(), tx, req)
	if err != nil || !job.currentConfig || job.JobID != testJob || job.CallID != testCall || len(tx.steps) != 0 {
		t.Fatalf("current admission job=%+v err=%v remaining=%d", job, err, len(tx.steps))
	}
}

func TestActualCatalogTextAdmissionPreservesBudgetAndSkipsOldHold(t *testing.T) {
	now := time.Now().UTC()
	source := models.PriceSource{Provider: "aicost", ModelID: "upstream", Group: "group", BillingMode: models.BillingProviderLedger,
		PriceMultiplier: "1.2", AICostBilling: &models.AICostBilling{Group: "group", QuotaPerUSD: 500000, PointsPerUSD: "1"},
		CatalogActualOnly: &models.AICostCatalogActualBasis{ReceiptID: testActivation, Scope: "scope", Group: "group", ModelID: "upstream",
			CatalogVersion: "withdrawal", ObservedAt: now}}
	for _, tc := range []struct {
		name, balance, scope string
		fits                 bool
		want                 error
	}{
		{"allow-positive", "0.000001", "scope", true, nil},
		{"deny-no-balance", "0", "scope", true, wallet.ErrInsufficientPoints},
		{"deny-exhausted-key", "50", "scope", false, apikey.ErrLimit},
		{"deny-mismatched-scope", "50", "other", true, ErrAdmission},
	} {
		t.Run(tc.name, func(t *testing.T) {
			copySource := source
			basis := *copySource.CatalogActualOnly
			basis.Scope = tc.scope
			copySource.CatalogActualOnly = &basis
			raw, err := json.Marshal(copySource)
			if err != nil {
				t.Fatal(err)
			}
			req := PostpayRequest{ReserveRequest: storeRequest(), ModelID: "current-text", Capability: "text", Endpoint: "chat"}
			req.QuoteID, req.KeyID = "", testKey
			steps := append(initialStoreSteps(), rowStep("public.schema_migrations", true), rowStep("public.model_offerings", testOffering),
				admissionTimeStep(req.KeyID, now), activationSchemaStep(true), rowStep("to_regclass('public.model_current_configurations')", true),
				rowStep("FOR SHARE OF c", testActivation, "text", "chat", "scope", "upstream", "0.000000",
					[]byte(`{"activation_max_output_tokens":4096,"text_wire_protocol":"openai_chat"}`), []byte(`{"model_name":"upstream"}`), []byte(`{"unit":"request","per_request":"4.56"}`),
					testOffering, 2, now.Add(-time.Minute), raw, "request", true, testPrice, (*time.Time)(nil)))
			if tc.scope == "scope" {
				keyCheck := rowStep("model_billing_snapshot", tc.fits)
				keyCheck.queryArgs = func(args []any) {
					if args[3] != "" {
						t.Fatalf("actual-only text must not use an old Key ceiling: %v", args)
					}
				}
				steps = append(steps, activationSchemaStep(true), lockKeyForAdmissionStep(), keyCheck)
				if tc.fits {
					steps = append(steps, walletFundingStep(t, "0", tc.balance))
				}
				if tc.want == nil {
					intent := rowStep("FROM public.model_current_configurations c WHERE c.offering_id=$4 AND c.config_token=$5", testJob)
					intent.queryArgs = func(args []any) {
						if args[2] != "" || args[9] != "0" || args[10] != "0.000000" || args[11] != testPrice {
							t.Fatalf("actual-only intent used a quote, hold, or wrong version: %v", args)
						}
					}
					steps = append(steps, intent, rowStep("request_fingerprint,dispatch_constraints,dispatch_pricing", testCall))
				}
			}
			tx := &storeTx{t: t, steps: steps}
			job, err := (Store{}).AdmitPostpayTx(t.Context(), tx, req)
			if !errors.Is(err, tc.want) || len(tx.steps) != 0 || tc.want == nil && (job.JobID != testJob || job.QuotedUsage.Requests != 0) {
				t.Fatalf("actual-only job=%+v err=%v remaining=%d", job, err, len(tx.steps))
			}
		})
	}
}

func TestActivationMediaRequiresEvidenceFromSameContract(t *testing.T) {
	now := time.Now().UTC()
	const maximum = "2.000000"
	rule := []byte(`{"unit":"request","per_request":"2"}`)
	constraints := []byte(`{"quote_contract":{"fixed_maximum":1,"platform_maximum":1,"parameters":{}}}`)
	contract := pricing.Contract{ID: testActivation, Configured: true, Unit: pricing.Request,
		FixedMaximum: 1, PlatformMaximum: 1, ReviewMaxPoints: maximum, AllowedParameters: map[string]pricing.ParameterSpec{}}
	price := pricing.Version{ID: testPrice, OfferingID: testOffering, Rule: pricing.Rule{Unit: pricing.Request, PerRequest: "2"}}
	req := PostpayRequest{ReserveRequest: storeRequest(), ModelID: "configured-image", Capability: "image_generation", Endpoint: "image_generation"}
	bounds, err := pricing.DeriveBounds(contract, price, req.RequestParameters)
	if err != nil {
		t.Fatal(err)
	}
	for _, matching := range []bool{true, false} {
		activation := activationStep(now, req.Capability, req.Endpoint, maximum, constraints, rule)
		quoteActivation := activationStep(now, req.Capability, req.Endpoint, maximum, constraints, rule)
		if !matching {
			quoteActivation.row.values[0] = testReview
		}
		steps := append(initialStoreSteps(), rowStep("public.schema_migrations", true), rowStep("public.model_offerings", testOffering),
			rowStep("user_activation_entitlements", now), activationSchemaStep(true), activation,
			rowStep("FROM public.quotes", testOffering, testPrice, maximum, maximum, now.Add(time.Minute), false),
			activationSchemaStep(true), quoteActivation)
		if matching {
			evidence := rowStep("e.activation_id=$2::uuid AND e.publication_review_id IS NULL", []byte(`{"requests":1}`),
				[]byte(`{"requests":1}`), []byte(req.RequestParameters), bounds.Fingerprint)
			evidence.queryArgs = func(args []any) {
				if args[1] != testActivation {
					t.Fatalf("unexpected evidence provenance: %v", args)
				}
			}
			steps = append(steps, evidence, walletFundingStep(t, maximum, maximum), writeStep("UPDATE public.quotes"),
				rowStep("INSERT INTO public.generation_jobs", testJob), rowStep("dispatch_activation_id", testCall))
			steps = append(steps, postpayWalletSteps(maximum)...)
			steps = append(steps, writeStep("UPDATE public.wallets"), writeStep("INSERT INTO public.wallet_ledger"))
		}
		tx := &storeTx{t: t, steps: steps}
		job, err := (Store{}).AdmitPostpayTx(t.Context(), tx, req)
		if matching && (err != nil || job.QuotedUsage.Requests != 1 || job.CallID != testCall) ||
			!matching && !errors.Is(err, ErrQuoteEvidence) || len(tx.steps) != 0 {
			t.Fatalf("matching=%v job=%+v error=%v remaining=%d", matching, job, err, len(tx.steps))
		}
	}
}

func TestVersionedCurrentConfigurationAcceptsOriginalSnapshotQuoteFingerprint(t *testing.T) {
	now := time.Now().UTC()
	const maximum = "2.000000"
	rule := []byte(`{"unit":"request","per_request":"2"}`)
	constraints := []byte(`{"quote_contract":{"fixed_maximum":1,"platform_maximum":1,"parameters":{}}}`)
	contract := pricing.Contract{ID: testActivation, Configured: true, CurrentConfiguration: true, Unit: pricing.Request,
		FixedMaximum: 1, PlatformMaximum: 1, ReviewMaxPoints: maximum, AllowedParameters: map[string]pricing.ParameterSpec{}}
	for _, test := range []struct {
		name, quoteVersion, fingerprintVersion string
		wantErr                                bool
	}{
		{"legacy snapshot", testActivation, testActivation, false},
		{"pinned version", testPrice, testPrice, false},
		{"copied legacy fingerprint", testPrice, testActivation, true},
	} {
		t.Run(test.name, func(t *testing.T) {
			req := ReserveRequest{QuoteID: testQuote, RequestParameters: []byte(`{}`)}
			price := pricing.Version{ID: test.fingerprintVersion, OfferingID: testOffering,
				Number: 2, EffectiveAt: now.Add(-time.Minute), Rule: pricing.Rule{Unit: pricing.Request, PerRequest: "2"}}
			q, fingerprint, err := pricing.NewBoundedQuote(contract, price, req.RequestParameters, now, now.Add(time.Minute))
			if err != nil {
				t.Fatal(err)
			}
			q.VersionID = test.quoteVersion
			tx := &storeTx{t: t, steps: []storeStep{activationSchemaStep(true),
				rowStep("to_regclass('public.model_current_configurations')", true),
				rowStep("FOR SHARE OF c", testActivation, "image_generation", "image_generation", "scope", "upstream", maximum,
					constraints, []byte(`{"model_name":"upstream"}`), rule, testOffering, 2, price.EffectiveAt,
					[]byte(`{"provider":"aicost","price_multiplier":"1"}`), "request", true, testPrice, (*time.Time)(nil)),
				rowStep("model_quote_snapshot->'expected_usage'", []byte(`{"requests":1}`), []byte(`{"requests":1}`), []byte(req.RequestParameters), fingerprint)}}
			got, err := (repository{tx: tx}).verifyQuote(t.Context(), req, reservationQuote{Quote: q}, now, true, testActivation)
			if test.wantErr {
				if !errors.Is(err, ErrQuoteEvidence) {
					t.Fatalf("mismatched fingerprint accepted: %+v, %v", got, err)
				}
			} else if err != nil || got.Price.ID != testPrice || got.StoredFingerprint != fingerprint {
				t.Fatalf("quote did not verify against its original fingerprint and pin the current immutable price: %+v, %v", got, err)
			}
		})
	}
}

func TestActivatedTextOutputLimit(t *testing.T) {
	for _, raw := range []string{`{}`, `{"max_completion_tokens":1}`, `{"max_tokens":4097}`, `{"max_tokens":null}`, `{"max_tokens":1,"max_completion_tokens":1}`} {
		var body map[string]json.RawMessage
		if err := json.Unmarshal([]byte(raw), &body); err != nil {
			t.Fatal(err)
		}
		err := applyActivationTextLimit(body, 4096)
		switch raw {
		case `{}`:
			if err != nil || string(body["max_tokens"]) != "4096" {
				t.Fatalf("default max_tokens: %q, %v", body["max_tokens"], err)
			}
		case `{"max_completion_tokens":1}`:
			if err != nil || body["max_tokens"] != nil {
				t.Fatalf("valid max_completion_tokens: %+v, %v", body, err)
			}
		default:
			if !errors.Is(err, ErrStoreInput) {
				t.Fatalf("invalid limit %s: %v", raw, err)
			}
		}
	}
}

func TestTieredLedgerSettlementCanOverdrawWithoutWalletHold(t *testing.T) {
	const charge = "4.500004"
	const zero = "0.000000"
	charged := zero
	source := models.PriceSource{PriceMultiplier: "2.5", AICostBilling: &models.AICostBilling{PointsPerUSD: "2"}}
	steps := []storeStep{
		rowStep("FOR NO KEY UPDATE", testUser),
		rowStep("FOR UPDATE OF j,c", "running", "running", "", "upstream-request", "tiered", []byte(`{"unit":"tiered"}`),
			(*string)(nil), &charged, source, zero, "execution"),
		writeStep("UPDATE public.upstream_calls"), writeStep("INSERT INTO public.usage_records"),
	}
	steps = append(steps, postpayWalletSteps("0.100000")...)
	steps = append(steps, writeStep("UPDATE public.wallets"), storeStep{sql: "INSERT INTO public.wallet_ledger", exec: func(args []any) (pgconn.CommandTag, error) {
		if args[2] != "generation_charge" || args[4] != "-"+charge || args[5] != zero || args[6] != "-4.400004" {
			t.Fatalf("tiered charge or wallet delta incorrect: %v", args)
		}
		return pgconn.NewCommandTag("INSERT 0 1"), nil
	}}, writeStep("UPDATE public.usage_records"), writeStep("UPDATE public.generation_jobs"))
	tx := &storeTx{t: t, steps: steps}
	got, err := (Store{}).SettlePostpayTx(t.Context(), tx, PostpaySettlementRequest{UserID: testUser, JobID: testJob, CallID: testCall,
		Evidence: &PostpayEvidence{Source: "upstream_log", UpstreamEventID: "upstream-request", ConsumeRaw: "1.0000009", RefundRaw: "0.1"}})
	if err != nil || got.Status != Succeeded || got.ChargedPoints.String() != charge || len(tx.steps) != 0 {
		t.Fatalf("ledger-only settlement got %+v, err %v, remaining %d", got, err, len(tx.steps))
	}
}

func TestPendingDispatchIncludesCurrentAndLegacyProvenance(t *testing.T) {
	tx := &storeTx{t: t, steps: []storeStep{rowStep("j.reservation_id IS NULL", testJob, testUser)}}
	got, err := (repository{tx: tx}).pendingDispatches(t.Context(), "")
	if err != nil || len(got) != 1 || got[0].JobID != testJob || len(tx.steps) != 0 {
		t.Fatalf("pending=%v error=%v remaining=%d", got, err, len(tx.steps))
	}
	query := strings.Join(tx.queries, " ")
	for _, predicate := range []string{
		`to_jsonb(j)->>'model_billing_snapshot' IS NOT NULL`,
		`OR c.dispatch_review_id IS NOT NULL`,
		`OR to_jsonb(c)->>'dispatch_activation_id' IS NOT NULL`,
	} {
		if !strings.Contains(query, predicate) {
			t.Errorf("pending dispatch SQL missing %q", predicate)
		}
	}
	if !strings.Contains(query, "(c.observed_result IS NOT NULL OR ("+mediaTaskIDSQL+" IS NOT NULL AND j.capability <> 'text'))") {
		t.Fatal("response-incomplete text tasks must not be treated as output-bearing reconciliations")
	}
}
