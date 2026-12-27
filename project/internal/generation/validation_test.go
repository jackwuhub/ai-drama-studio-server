package generation

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"image/png"
	"slices"
	"testing"
	"time"

	"ai-drama-studio-server/internal/models"
	"ai-drama-studio-server/internal/pricing"
	"ai-drama-studio-server/internal/wallet"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
)

type validationDB struct{ tx pgx.Tx }

func (db validationDB) Begin(context.Context) (pgx.Tx, error) { return db.tx, nil }

type validationTx struct {
	*storeTx
	rolledBack bool
}

func (tx *validationTx) Rollback(context.Context) error { tx.rolledBack = true; return nil }

func TestValidationBodyUsesReviewedParametersAndReference(t *testing.T) {
	for _, test := range []struct {
		capability     string
		videoRef       bool
		wantImage      bool
		wantParameters string
		wantDuration   string
	}{
		{"image_generation", false, false, `{"count":2,"size":"small"}`, ""},
		{"image_edit", false, true, `{"count":2,"size":"small"}`, ""},
		{"video_generation", false, false, `{"count":5,"size":"small"}`, "5"},
		{"video_generation", true, true, `{"count":5,"size":"small"}`, "5"},
	} {
		body, err := validationBody(models.ValidationContract{Capability: test.capability, VideoReferenceImage: test.videoRef,
			Parameters: map[string]pricing.ParameterSpec{"count": {Minimum: 2, Maximum: 5}, "size": {Values: []string{"small", "large"}}}})
		if err != nil {
			t.Fatal(err)
		}
		payload, request, err := prepareGeneration(SubmitRequest{ModelID: "reviewed", Capability: test.capability, Body: body})
		if err != nil || string(request.RequestParameters) != test.wantParameters {
			t.Fatalf("test parameters=%s want=%s err=%v", request.RequestParameters, test.wantParameters, err)
		}
		if test.capability == "video_generation" && (string(payload["duration"]) != test.wantDuration || payload["count"] != nil) {
			t.Fatalf("video test duration payload=%v err=%v", payload, err)
		}
		if err != nil || (payload["image"] != nil) != test.wantImage {
			t.Fatalf("%v: payload=%v request=%+v err=%v", test, payload, request, err)
		}
		if test.wantImage {
			image, extension, err := decodeEditImage(payload["image"])
			info, decodeErr := png.DecodeConfig(bytes.NewReader(image))
			if err != nil || decodeErr != nil || extension != "png" || info.Width != 512 || info.Height != 512 {
				t.Fatalf("invalid reference image: %+v %s %v %v", info, extension, err, decodeErr)
			}
		}
	}
	body, err := validationBody(models.ValidationContract{Capability: "text", MaxOutputTokens: 10})
	if err != nil || !bytes.Contains(body, []byte(`"max_tokens":10`)) || !bytes.Contains(body, []byte(`"stream":true`)) {
		t.Fatalf("unexpected text body: %s %v", body, err)
	}
}

func TestValidationRejectsDraftWithoutWriting(t *testing.T) {
	steps := append(initialStoreSteps(), rowStep("user_activation_entitlements", time.Now()), rowStep("offering_id_for_legacy_model_key", testOffering), rowStep("public.schema_migrations", true),
		storeStep{sql: "status='published' FOR SHARE", row: storeRow{err: pgx.ErrNoRows}})
	tx := &validationTx{storeTx: &storeTx{t: t, steps: steps}}
	service := &Service{DB: validationDB{tx}}
	result, streaming, err := service.SubmitValidation(t.Context(), ValidationRequest{UserID: testUser, ModelID: "draft", IdempotencyKey: "validation"}, func([]byte) error {
		t.Fatal("invalid model emitted a frame")
		return nil
	})
	if !errors.Is(err, models.ErrReviewUnavailable) || result.JobID != "" || streaming || !tx.rolledBack || len(tx.steps) != 0 {
		t.Fatalf("result=%+v streaming=%v err=%v rollback=%v remaining=%d", result, streaming, err, tx.rolledBack, len(tx.steps))
	}
}

func TestValidationReplayReturnsOriginalJobWithoutCatalogOrQuote(t *testing.T) {
	const skill = "00000000-0000-4000-8000-000000000099"
	for _, matching := range []bool{true, false} {
		fingerprint := validationFingerprint("reviewed", skill)
		if !matching {
			fingerprint = validationFingerprint("reviewed", "")
		}
		steps := []storeStep{rowStep("FROM public.users", true),
			rowStep("LEFT JOIN public.upstream_calls", testJob, "", testCall, fingerprint, testQuote, "", false)}
		if matching {
			steps = append(steps, rowStep("OR to_jsonb(c)->>'dispatch_activation_id' IS NOT NULL", testCall, "image_edit", "upstream", "running", "", "", "scope",
				json.RawMessage(nil), json.RawMessage(nil), json.RawMessage(`{"n":1}`), json.RawMessage(nil), []byte(nil), "", "", false, true, false, false, (*xiaoxiaoStatementTerms)(nil), false, json.RawMessage(nil), json.RawMessage(nil)))
		}
		tx := &validationTx{storeTx: &storeTx{t: t, steps: steps}}
		service := &Service{DB: validationDB{tx}}
		result, streaming, err := service.SubmitValidation(t.Context(), ValidationRequest{UserID: testUser, ModelID: "reviewed", SkillID: skill, IdempotencyKey: "validation"}, func([]byte) error {
			t.Fatal("replay emitted a frame")
			return nil
		})
		if (matching && (err != nil || !result.Replayed || result.JobID != testJob)) || (!matching && !errors.Is(err, ErrStoreConflict)) || streaming || !tx.rolledBack || len(tx.steps) != 0 {
			t.Fatalf("matching=%v result=%+v streaming=%v err=%v rollback=%v remaining=%d", matching, result, streaming, err, tx.rolledBack, len(tx.steps))
		}
	}
}

func TestMediaValidationRollsBackQuoteAndIntent(t *testing.T) {
	t.Run("insufficient wallet", func(t *testing.T) { testMediaValidationRollback(t, false) })
	t.Run("offering rejects the selected Skill", func(t *testing.T) { testMediaValidationRollback(t, true) })
}

func testMediaValidationRollback(t *testing.T, skillEnabled bool) {
	now := time.Now().UTC()
	const modelID = "reviewed"
	const capability = "image_edit"
	const parameters = `{"n":1}`
	constraints := []byte(`{"quote_contract":{"fixed_maximum":1,"platform_maximum":1,"parameters":{"n":{"maximum":1}}}}`)
	rule := []byte(`{"unit":"request","per_request":"2"}`)
	quoteModel := rowStep("AND o.id=($2::text)::uuid", testOffering, modelID, "Test model", "", capability, []byte(parameters),
		"request", "2 points per request", "2.000000", testReview, constraints, testPrice, 1, now.Add(-time.Minute), (*time.Time)(nil), rule)
	contract := pricing.Contract{ID: testReview, Reviewed: true, TestPassed: true, Unit: pricing.Request, FixedMaximum: 1,
		PlatformMaximum: 1, ReviewMaxPoints: "2.000000", AllowedParameters: map[string]pricing.ParameterSpec{"n": {Maximum: 1}}}
	version := pricing.Version{ID: testPrice, OfferingID: testOffering, Rule: pricing.Rule{Unit: pricing.Request, PerRequest: "2"}}
	bounds, err := pricing.DeriveBounds(contract, version, []byte(parameters))
	if err != nil {
		t.Fatal(err)
	}
	var createdQuote string
	usage := []byte(`{"requests":1}`)
	steps := append(initialStoreSteps(), rowStep("user_activation_entitlements", now), rowStep("offering_id_for_legacy_model_key", testOffering), rowStep("public.schema_migrations", true),
		rowStep("status='published' FOR SHARE", testOffering), activationSchemaStep(false), rowStep("AND o.id=$2 FOR SHARE", capability, constraints), activationSchemaStep(false), quoteModel)
	steps = append(steps, rowStep("FROM public.users", true), storeStep{sql: "j.offering_id=($4::text)::uuid", row: storeRow{err: pgx.ErrNoRows}})
	steps = append(steps, admissionSchemaStep(false, false, true), rowStep("SELECT 1 FROM public.model_offerings", 1), rowStep("user_activation_entitlements", now), activationSchemaStep(false), quoteModel,
		storeStep{sql: "INSERT INTO public.quotes", exec: func(args []any) (pgconn.CommandTag, error) {
			createdQuote = args[0].(string)
			if args[1] != testUser || args[2] != testOffering || args[4].(json.RawMessage) == nil || string(args[4].(json.RawMessage)) != parameters || args[5] != "2.000000" || args[6] != "2.000000" || args[9] != "" {
				t.Fatalf("unexpected quote: %v", args[1:])
			}
			return pgconn.NewCommandTag("INSERT 0 1"), nil
		}},
		storeStep{sql: "INSERT INTO public.quote_usage_evidence", exec: func(args []any) (pgconn.CommandTag, error) {
			if args[0] != createdQuote || args[4] != bounds.Fingerprint || args[8] != testReview {
				t.Fatalf("unexpected evidence: %v", args)
			}
			return pgconn.NewCommandTag("INSERT 0 1"), nil
		}},
		rowStep("FROM public.quotes", testOffering, testPrice, "2.000000", "2.000000", now.Add(time.Minute), false), activationSchemaStep(false), quoteModel,
		rowStep("JOIN public.quote_usage_evidence", usage, usage, []byte(parameters), bounds.Fingerprint),
		rowStep("WITH eligible AS", "upstream", testReview, "scope", constraints, "2.000000", []byte(`{}`), models.PriceSource{PriceMultiplier: "2"}),
	)
	walletPoints := "1.999999"
	var skillID string
	wantErr := wallet.ErrInsufficientPoints
	if skillEnabled {
		skillID, walletPoints, wantErr = "00000000-0000-4000-8000-000000000099", "3.000000", ErrValidationSkill
	}
	steps = append(steps, walletFundingStep(t, "2", walletPoints))
	if skillEnabled {
		steps = append(steps, writeStep("UPDATE public.quotes"), rowStep("INSERT INTO public.generation_jobs", testJob), rowStep("INSERT INTO public.upstream_calls", testCall))
		steps = append(steps, postpayWalletSteps(walletPoints)...)
		steps = append(steps, writeStep("UPDATE public.wallets"), writeStep("INSERT INTO public.wallet_ledger"), storeStep{sql: "FROM public.skills s", row: storeRow{err: pgx.ErrNoRows}, queryArgs: func(args []any) {
			if !slices.Equal(args, []any{skillID, testOffering, capability}) {
				t.Fatalf("Skill must be checked against the admitted offering UUID and capability: %v", args)
			}
		}})
	}
	tx := &validationTx{storeTx: &storeTx{t: t, steps: steps}}
	service := &Service{DB: validationDB{tx}}
	result, streaming, err := service.SubmitValidation(t.Context(), ValidationRequest{UserID: testUser, ModelID: modelID, SkillID: skillID, IdempotencyKey: "validation"}, func([]byte) error {
		t.Fatal("media emitted a frame")
		return nil
	})
	if !errors.Is(err, wantErr) || result.JobID != "" || streaming || !tx.rolledBack || len(tx.steps) != 0 {
		t.Fatalf("result=%+v streaming=%v err=%v rollback=%v remaining=%d", result, streaming, err, tx.rolledBack, len(tx.steps))
	}
}
