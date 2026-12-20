package models

import (
	"context"
	"errors"
	"os"
	"testing"
	"time"

	"ai-drama-studio-server/internal/testdb"
	"github.com/jackc/pgx/v5/pgxpool"
)

func TestDraftProbePublicationPostgresRollback(t *testing.T) {
	if os.Getenv("DRAFT_PROBE_ROLLBACK_TEST") != "1" {
		t.Skip("requires a disposable local database with migrations through 58 and a fixture AICost catalog")
	}
	must := func(stage string, err error) {
		if err != nil {
			t.Fatalf("%s: %T", stage, err)
		}
	}
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	dsn := os.Getenv("DATABASE_URL")
	must("safe database URL", testdb.Validate(dsn))
	pool, err := pgxpool.New(ctx, dsn)
	must("pool", err)
	defer pool.Close()
	must("safe connected database", testdb.VerifyConnected(ctx, pool))
	tx, err := pool.Begin(ctx)
	must("transaction", err)
	defer tx.Rollback(context.Background())
	var operator, offering, version string
	platformID := ChannelModelID(AICostPrimaryScope, draftImageModel)
	must("operator", tx.QueryRow(ctx, `SELECT id::text FROM public.operators WHERE status='active' LIMIT 1`).Scan(&operator))
	must("draft fixture", tx.QueryRow(ctx, `WITH latest AS (
  SELECT id,catalog_version,payload FROM public.upstream_catalog_snapshots WHERE source_scope='primary-token' AND fetch_status='succeeded'
  ORDER BY fetched_at DESC,id DESC LIMIT 1
 ), spec AS (
  SELECT id,catalog_version,model FROM latest CROSS JOIN LATERAL jsonb_array_elements(payload#>'{data,models}') AS m(model)
  WHERE model->>'model_name'='gpt-image-2'
 ), offer AS (
  INSERT INTO public.model_offerings(id,upstream_snapshot_id,public_model_id,upstream_model_id,display_name,capability,created_by,updated_by)
   SELECT gen_random_uuid(),id,$2,'gpt-image-2','gpt-image-2','image_generation',$1,$1 FROM spec RETURNING id
 ), price AS (
  INSERT INTO public.price_versions(id,offering_id,version_no,billing_unit,pricing_rule,upstream_reference,currency_or_unit,effective_at,created_by)
  SELECT gen_random_uuid(),offer.id,1,'request','{"unit":"request","per_request":"0.050400"}',
  jsonb_build_object('provider','aicost','snapshot_id',spec.id,'catalog_version',COALESCE(spec.catalog_version,''),'model_id','gpt-image-2',
   'group','gpt-image-2-主','upstream_spec',spec.model,'price_multiplier','1','aicost_billing',
   '{"group":"gpt-image-2-主","quota_per_usd":500000,"points_per_usd":"7.2","markup_percent":"0"}'::jsonb),
  'points',clock_timestamp(),$1 FROM spec CROSS JOIN offer RETURNING id,offering_id
  ) SELECT offering_id::text,id::text FROM price`, operator, platformID).Scan(&offering, &version))
	store := NewReviewPreflightStore(tx)
	plan, err := store.LoadDraftImagePilot(ctx, operator, offering)
	must("read plan against actual catalog", err)
	listed, err := store.Preflight(ctx, operator, offering, time.Now())
	must("listing-only preflight", err)
	if listed.Status != "draft" || listed.ListedOnly || len(listed.Missing) == 0 {
		t.Fatalf("expected explicit listing with invocation gaps: %+v", listed)
	}
	if _, err := ReadValidationContract(ctx, tx, platformID, time.Now()); !errors.Is(err, ErrReviewUnavailable) {
		t.Fatalf("listing-only offering exposed the reviewed validation path: %v", err)
	}
	if _, _, _, err := ReadReservationQuoteModel(ctx, tx, platformID, time.Now()); !errors.Is(err, ErrReviewUnavailable) {
		t.Fatalf("listing-only offering exposed quotes: %v", err)
	}
	items, err := NewPublicStore(tx).ListPublic(ctx, "", nil, time.Now())
	must("public API projection", err)
	for _, item := range items {
		if item.OfferingID == offering {
			t.Fatal("listing-only offering was advertised as callable")
		}
	}
	eligible, err := EligibleIDs(ctx, tx, []string{offering}, time.Now())
	must("Key whitelist eligibility", err)
	if eligible[offering] {
		t.Fatal("listing-only offering was eligible for Key whitelist")
	}
	var approvals int
	must("count reviews before test", tx.QueryRow(ctx, `SELECT count(*) FROM public.model_publication_reviews WHERE offering_id=$1`, offering).Scan(&approvals))
	if approvals != 0 {
		t.Fatal("listing fabricated an invocation approval")
	}
	_, err = store.LoadDraftImagePilot(ctx, operator, offering)
	must("draft test still available while listed", err)
	const key = "qa-rollback-probe-attempt"
	const requestID = "qa-rollback-not-a-live-request"
	reserve := func(key string) bool {
		tag, err := tx.Exec(ctx, `INSERT INTO public.draft_image_probe_attempts(offering_id,price_version_id,operator_id,attempt_key,status)
  VALUES($1,$2,$3,$4,'running') ON CONFLICT DO NOTHING`, offering, version, operator, key)
		must("reservation", err)
		return tag.RowsAffected() == 1
	}
	if !reserve(key) || reserve(key) || reserve(key+"-other") {
		t.Fatal("reservation did not reject duplicate")
	}
	_, err = tx.Exec(ctx, `UPDATE public.draft_image_probe_attempts SET request_id=$2 WHERE offering_id=$1`, offering, requestID)
	must("remember request ID before reconciliation", err)
	var now time.Time
	must("fixture timestamp", tx.QueryRow(ctx, `SELECT clock_timestamp()`).Scan(&now))
	proof := DraftImagePilotProof{RequestID: requestID, AttemptKey: key, TestedAt: now, LedgerVerified: true, ResultVerified: true}
	mismatched := proof
	mismatched.RequestID = "qa-rollback-different-request"
	if _, err := store.ImportDraftImagePilot(ctx, operator, plan, mismatched); !errors.Is(err, ErrReviewConflict) {
		t.Fatalf("evidence accepted under a different upstream request: %v", err)
	}
	var leaked bool
	must("check mismatched proof rollback", tx.QueryRow(ctx, `SELECT EXISTS(SELECT 1 FROM public.model_tests WHERE offering_id=$1)
		OR EXISTS(SELECT 1 FROM public.model_capabilities WHERE offering_id=$1)
		OR EXISTS(SELECT 1 FROM public.draft_image_probe_attempts WHERE offering_id=$1 AND (status<>'running' OR request_id IS DISTINCT FROM $2 OR test_id IS NOT NULL))`, offering, requestID).Scan(&leaked))
	if leaked {
		t.Fatal("mismatched proof left evidence or altered the original receipt")
	}
	evidence, err := store.ImportDraftImagePilot(ctx, operator, plan, proof)
	must("transactional proof simulation", err)
	var status, testID, offeringState string
	must("receipt", tx.QueryRow(ctx, `SELECT a.status,a.test_id::text,o.status FROM public.draft_image_probe_attempts a JOIN public.model_offerings o ON o.id=a.offering_id WHERE a.offering_id=$1`, offering).Scan(&status, &testID, &offeringState))
	if status != "verified" || testID != evidence.TestID || offeringState != "draft" {
		t.Fatal("mismatched receipt or unexpected listing")
	}
	review, err := store.Preflight(ctx, operator, offering, time.Now())
	must("publication preflight", err)
	if review.ListedOnly || len(review.Missing) != 1 || review.Missing[0] != "publication_evidence" {
		t.Fatalf("unexpected preflight gaps %v", review.Missing)
	}
	if _, _, _, err := ReadReservationQuoteModel(ctx, tx, platformID, time.Now()); !errors.Is(err, ErrReviewUnavailable) {
		t.Fatalf("legacy pilot alone exposed quotes, without explicit publication: %v", err)
	}
	if err := setOfferingActivatedTx(ctx, tx, operator, offering, nil); !errors.Is(err, ErrActivationConfiguration) {
		t.Fatalf("pilot proof replaced a saved model configuration: %v", err)
	}
	_, err = tx.Exec(ctx, `INSERT INTO public.model_capability_template_versions(model_id,version,specification,created_by,offering_id)
		VALUES($3,1,jsonb_set('{"schema_version":1,"model_id":"gpt-image-2","capabilities":[{"id":"image_generation","adapter":"openai_image","parameters":[{"name":"prompt","type":"text"}]}]}'::jsonb,'{model_id}',to_jsonb($3::text)),$1,$2)`, operator, offering, platformID)
	must("save model configuration after pilot", err)
	must("publish using explicit activation rather than legacy pilot", setOfferingActivatedTx(ctx, tx, operator, offering, nil))
	must("unpublish", unpublishOfferingTx(ctx, tx, operator, offering))
	if _, _, _, err := ReadReservationQuoteModel(ctx, tx, platformID, time.Now()); !errors.Is(err, ErrActivationConfiguration) {
		t.Fatalf("quote available after unpublish: %v", err)
	}
	if _, err := ReadValidationContract(ctx, tx, platformID, time.Now()); !errors.Is(err, ErrReviewUnavailable) {
		t.Fatalf("post-publication test still available after unpublish: %v", err)
	}
	must("rollback", tx.Rollback(ctx))
	var persists bool
	must("verify clean rollback", pool.QueryRow(ctx, `SELECT EXISTS(SELECT 1 FROM public.model_offerings WHERE id=$1) OR EXISTS(SELECT 1 FROM public.model_tests WHERE id=$2) OR EXISTS(SELECT 1 FROM public.draft_image_probe_attempts WHERE offering_id=$1)`, offering, testID).Scan(&persists))
	if persists {
		t.Fatal("simulation fixture persisted")
	}
	t.Log("legacy pilot proof alone did not grant quotes or dispatch; explicit publication and withdrawal verified; no network")
}
