package models

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"testing"
	"time"

	"ai-drama-studio-server/internal/testdb"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"
)

func TestDirectActivationPostgresRollback(t *testing.T) {
	if os.Getenv("DIRECT_ACTIVATION_ROLLBACK_TEST") != "1" {
		t.Skip("requires a disposable local database with migrations through 62")
	}
	ctx, cancel := context.WithTimeout(t.Context(), 15*time.Second)
	defer cancel()
	must := func(stage string, err error) {
		t.Helper()
		if err != nil {
			t.Fatalf("%s: %v", stage, err)
		}
	}
	dsn := os.Getenv("DATABASE_URL")
	must("safe database URL", testdb.Validate(dsn))
	pool, err := pgxpool.New(ctx, dsn)
	must("pool", err)
	defer pool.Close()
	must("safe connected database", testdb.VerifyConnected(ctx, pool))
	tx, err := pool.Begin(ctx)
	must("transaction", err)
	defer tx.Rollback(context.Background())
	var operator, user, offering, priceID string
	var modelID string
	_, err = tx.Exec(ctx, `SET LOCAL lock_timeout='2s'`)
	must("lock timeout", err)
	must("new identities", tx.QueryRow(ctx, `SELECT gen_random_uuid()::text,gen_random_uuid()::text,'mdl-'||replace(gen_random_uuid()::text,'-','')`).Scan(&operator, &user, &modelID))
	_, err = tx.Exec(ctx, `INSERT INTO public.operators(id,account,account_normalized,password_hash) VALUES($1,$2,$2,'disposable-test')`, operator, "activation_"+operator[:8])
	must("create operator fixture", err)
	_, err = tx.Exec(ctx, `INSERT INTO public.users(id,account,account_normalized,password_hash) VALUES($1,$2,$2,'disposable-test')`, user, "activation_"+user[:8])
	must("create user fixture", err)
	var snapshotID string
	var sourceSpec json.RawMessage
	must("catalog fixture", tx.QueryRow(ctx, `WITH spec AS (
		SELECT jsonb_build_object('model_name',$1::text,'model_type','image','quota_type',1,'model_price',0.01,
		'enable_groups','["g"]'::jsonb,'group_ratios','{"g":1}'::jsonb,'supported_endpoint_types','["image-generation"]'::jsonb) model
	), snapshot AS (
		INSERT INTO public.upstream_catalog_snapshots(id,source_scope,payload,payload_sha256,fetch_status)
		SELECT gen_random_uuid(),'primary-token',jsonb_build_object('data',jsonb_build_object('models',jsonb_build_array(model))),repeat('0',64),'succeeded' FROM spec RETURNING id
	) SELECT snapshot.id::text,spec.model FROM snapshot CROSS JOIN spec`, modelID).Scan(&snapshotID, &sourceSpec))
	must("offering fixture", tx.QueryRow(ctx, `INSERT INTO public.model_offerings(id,upstream_snapshot_id,public_model_id,upstream_model_id,display_name,capability,created_by,updated_by,channel_scope)
		VALUES(gen_random_uuid(),$3,$2,$2,'Direct activation smoke','image_generation',$1,$1,'primary-token') RETURNING id::text`, operator, modelID, snapshotID).Scan(&offering))
	must("price fixture", tx.QueryRow(ctx, `INSERT INTO public.price_versions(id,offering_id,version_no,billing_unit,pricing_rule,upstream_reference,currency_or_unit,effective_at,created_by)
		VALUES (gen_random_uuid(),$4,1,'request','{"unit":"request","per_request":"0.072"}',
		jsonb_build_object('provider','aicost','snapshot_id',$3::text,'model_id',$2::text,
		'group','g','upstream_spec',$5::jsonb,'price_multiplier','1','aicost_billing',
		'{"group":"g","quota_per_usd":500000,"points_per_usd":"7.2","markup_percent":"0"}'::jsonb),
		'points',clock_timestamp(),$1) RETURNING id::text`, operator, modelID, snapshotID, offering, sourceSpec).Scan(&priceID))
	rejectRawPublish := func(change string) {
		t.Helper()
		sp, err := tx.Begin(ctx)
		must("integrity savepoint", err)
		_, err = sp.Exec(ctx, `UPDATE public.model_offerings SET status='published',published_at=clock_timestamp()`+change+` WHERE id=$1`, offering)
		must("reset savepoint", sp.Rollback(ctx))
		var pgErr *pgconn.PgError
		if !errors.As(err, &pgErr) || pgErr.Message != "model publication requires a matching current activation contract" {
			t.Fatalf("raw incompatible publication was not rejected: %v", err)
		}
	}
	rejectRawPublish("") // A price alone is not an activation contract.
	must("new model publishes without any editing template", setOfferingActivatedTx(ctx, tx, operator, offering, nil))
	must("withdraw before testing saved incompatible template", unpublishOfferingTx(ctx, tx, operator, offering))
	var templateVersion int64
	must("save configuration, not a test receipt", tx.QueryRow(ctx, `INSERT INTO public.model_capability_template_versions(model_id,version,specification,created_by,offering_id)
		VALUES($2,1,jsonb_build_object('schema_version',1,'model_id',$2::text,'capabilities',
		'[{"id":"image_generation","adapter":"openai_image","parameters":[{"name":"unsupported_sample_field","type":"text"}]}]'::jsonb),$1,$3) RETURNING version`, operator, modelID, offering).Scan(&templateVersion))
	must("activate without a test receipt using source contract", setOfferingActivatedTx(ctx, tx, operator, offering, nil))
	var now time.Time
	must("database time", tx.QueryRow(ctx, `SELECT clock_timestamp()`).Scan(&now))
	initial, err := ReadActivation(ctx, tx, modelID, now)
	must("initial execution contract", err)
	if publicationOnly(initial.Constraints) || len(apiCapabilities("image_generation", initial.Constraints)) == 0 {
		t.Fatal("incompatible editor template disabled the working media adapter")
	}
	must("withdraw", unpublishOfferingTx(ctx, tx, operator, offering))
	rejectRawPublish(",capability='image_edit'") // Current price but the wrong endpoint.
	var manufactured bool
	must("verify publication did not create diagnostic evidence", tx.QueryRow(ctx, `SELECT EXISTS(SELECT 1 FROM public.model_execution_probe_attempts WHERE model_id=$1)
		OR EXISTS(SELECT 1 FROM public.model_connectivity_attempts WHERE offering_id=$2)
		OR EXISTS(SELECT 1 FROM public.model_publication_reviews WHERE offering_id=$2)
		OR EXISTS(SELECT 1 FROM public.model_tests WHERE offering_id=$2)`, modelID, offering).Scan(&manufactured))
	if manufactured {
		t.Fatal("publication fabricated diagnostics or review evidence")
	}
	assertStatus := func(want string) {
		t.Helper()
		status, err := checkConfiguredConnectivity(ctx, tx, initial)
		must("connectivity report", err)
		if status != want {
			t.Fatalf("connectivity report %q, want %q", status, want)
		}
	}
	assertStatus("untested")
	quoteBody := json.RawMessage(`{"n":1}`)
	configured := ConfiguredConnectivityTarget{ModelID: modelID, Endpoint: "image_generation", Wire: "openai_images", Scope: AICostPrimaryScope,
		TemplateVersion: templateVersion, Mapping: json.RawMessage(`{"mode":"image_generation"}`), Parameters: quoteBody}
	res, err := catalogUUID()
	must("fixture receipt ID", err)
	must("reserve configured connectivity attempt", BeginConfiguredConnectivityAttempt(ctx, tx, configured, operator, res))
	assertStatus("pending")
	must("republish with a pending test", setOfferingActivatedTx(ctx, tx, operator, offering, nil))
	assertStatus("pending")
	must("record configured connectivity failure", FinishConfiguredConnectivityAttempt(ctx, tx, configured, res, "failed"))
	assertStatus("failed")
	must("withdraw again", unpublishOfferingTx(ctx, tx, operator, offering))
	must("republish with a failed test", setOfferingActivatedTx(ctx, tx, operator, offering, nil))
	assertStatus("failed")
	_, err = tx.Exec(ctx, `INSERT INTO public.model_capability_template_versions(model_id,version,specification,created_by,offering_id)
		VALUES($1,2,jsonb_build_object('schema_version',1,'model_id',$1::text,'capabilities',
		'[{"id":"image_generation","adapter":"openai_image","parameters":[{"name":"prompt","type":"text"}]}]'::jsonb),$2,$3)`, modelID, operator, offering)
	must("save a newer nonmatching test configuration", err)
	assertStatus("stale")
	var savedConfig json.RawMessage
	must("read new immutable revision", tx.QueryRow(ctx, `SELECT specification FROM public.model_capability_template_versions WHERE model_id=$1 AND version=2`, modelID).Scan(&savedConfig))
	must("apply saved configuration while still published and test is stale", ApplyPublishedConfiguration(ctx, tx, operator, offering, 2, savedConfig))
	assertStatus("stale")
	must("database time", tx.QueryRow(ctx, `SELECT clock_timestamp()`).Scan(&now))
	model, err := NewPublicStore(tx).DetailPublic(ctx, modelID, now)
	must("public catalog", err)
	if model.OfferingID != offering {
		t.Fatal("wrong public offering")
	}
	ids, err := EligibleIDs(ctx, tx, []string{offering}, now)
	must("Key whitelist", err)
	if !ids[offering] {
		t.Fatal("newly activated offering is not Key eligible")
	}
	contract, err := ReadActivation(ctx, tx, modelID, now)
	must("execution contract", err)
	if contract.ID == initial.ID || contract.Price.ID != priceID {
		t.Fatal("new configuration did not rotate the activation while retaining the price ID")
	}
	var historical bool
	must("verify original contract unchanged", tx.QueryRow(ctx, `SELECT price_version_id=$2 AND constraints_json=$3::jsonb
		FROM model_activation_contracts WHERE id=$1`, initial.ID, priceID, initial.Constraints).Scan(&historical))
	if !historical {
		t.Fatal("old contract changed")
	}
	params, err := NewPublicStore(tx).QuoteParameters(ctx, modelID)
	must("quote parameters", err)
	if params["n"].Maximum != 1 {
		t.Fatal("invalid quote options")
	}
	quote, err := CreateReviewedQuoteTx(ctx, tx, user, "", offering, modelID, quoteBody, now)
	must("configured quote evidence", err)
	var source, activation string
	var historic bool
	must("quote readback", tx.QueryRow(ctx, `SELECT usage_source,activation_id::text,publication_review_id IS NOT NULL
		FROM public.quote_usage_evidence WHERE quote_id=$1`, quote.ID).Scan(&source, &activation, &historic))
	if source != "activation_contract" || activation != contract.ID || historic {
		t.Fatal("incorrect provenance")
	}
	must("withdraw before replacing price", unpublishOfferingTx(ctx, tx, operator, offering))
	_, err = tx.Exec(ctx, `UPDATE public.price_versions SET retired_at=clock_timestamp()+interval '1 second' WHERE id=$1`, priceID)
	must("retire original price", err)
	_, err = tx.Exec(ctx, `INSERT INTO public.price_versions(id,offering_id,version_no,billing_unit,pricing_rule,upstream_reference,currency_or_unit,effective_at,created_by)
		SELECT gen_random_uuid(),offering_id,2,billing_unit,pricing_rule,upstream_reference,currency_or_unit,clock_timestamp(),created_by
		FROM public.price_versions WHERE id=$1`, priceID)
	must("save new price without activation", err)
	rejectRawPublish("")
	must("rollback", tx.Rollback(ctx))
	var exists bool
	must("verify no seed remains", pool.QueryRow(ctx, `SELECT EXISTS(SELECT 1 FROM public.model_offerings WHERE id=$1)`, offering).Scan(&exists))
	if exists {
		t.Fatal("rollback fixture was persisted")
	}
}
