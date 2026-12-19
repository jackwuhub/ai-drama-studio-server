package models

import (
	"context"
	"encoding/json"
	"os"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
)

func TestDirectActivationPostgresRollback(t *testing.T) {
	if os.Getenv("DIRECT_ACTIVATION_ROLLBACK_TEST") != "1" {
		t.Skip("requires an approved database with migration 18 and an AICost catalog")
	}
	ctx, cancel := context.WithTimeout(t.Context(), 15*time.Second)
	defer cancel()
	must := func(stage string, err error) {
		t.Helper()
		if err != nil {
			t.Fatalf("%s: %v", stage, err)
		}
	}
	pool, err := pgxpool.New(ctx, os.Getenv("DATABASE_URL"))
	must("pool", err)
	defer pool.Close()
	tx, err := pool.Begin(ctx)
	must("transaction", err)
	defer tx.Rollback(context.Background())
	var operator, user, offering string
	var modelID string
	_, err = tx.Exec(ctx, `SET LOCAL lock_timeout='2s'`)
	must("lock timeout", err)
	must("pick existing identities", tx.QueryRow(ctx, `SELECT (SELECT id::text FROM public.operators WHERE status='active' LIMIT 1),
		(SELECT id::text FROM public.users WHERE status='active' LIMIT 1), 'qa-activation-'||gen_random_uuid()::text`).Scan(&operator, &user, &modelID))
	must("draft fixture", tx.QueryRow(ctx, `WITH latest AS (
		SELECT id,catalog_version,payload FROM public.upstream_catalog_snapshots WHERE source_scope='primary-token' AND fetch_status='succeeded'
		ORDER BY fetched_at DESC,id DESC LIMIT 1
	), spec AS (
		SELECT id,catalog_version,model FROM latest CROSS JOIN LATERAL jsonb_array_elements(payload#>'{data,models}') AS m(model)
		WHERE model->>'model_name'='gpt-image-2'
	), offer AS (
		INSERT INTO public.model_offerings(id,upstream_snapshot_id,public_model_id,upstream_model_id,display_name,capability,created_by,updated_by)
		SELECT gen_random_uuid(),id,$2,'gpt-image-2','Direct activation smoke','image_generation',$1,$1 FROM spec RETURNING id
	) INSERT INTO public.price_versions(id,offering_id,version_no,billing_unit,pricing_rule,upstream_reference,currency_or_unit,effective_at,created_by)
		SELECT gen_random_uuid(),offer.id,1,'request','{"unit":"request","per_request":"0.050400"}',
		jsonb_build_object('provider','aicost','snapshot_id',spec.id,'catalog_version',COALESCE(spec.catalog_version,''),'model_id','gpt-image-2',
		'group','gpt-image-2-主','upstream_spec',spec.model,'price_multiplier','1','aicost_billing',
		'{"group":"gpt-image-2-主","quota_per_usd":500000,"points_per_usd":"7.2","markup_percent":"0"}'::jsonb),
		'points',clock_timestamp(),$1 FROM spec CROSS JOIN offer RETURNING offering_id::text`, operator, modelID).Scan(&offering))
	must("activate without reviews", setOfferingActivatedTx(ctx, tx, operator, offering, nil))
	var now time.Time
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
	params, err := NewPublicStore(tx).QuoteParameters(ctx, modelID)
	must("quote parameters", err)
	if params["n"].Maximum != 1 {
		t.Fatal("invalid quote options")
	}
	quoteBody, err := json.Marshal(draftImageParameters(fixedDraftImageSettings()))
	must("encode offered quote parameters", err)
	quote, err := CreateReviewedQuoteTx(ctx, tx, user, "", offering, modelID, quoteBody, now)
	must("configured quote evidence", err)
	var source, activation string
	var historic bool
	must("quote readback", tx.QueryRow(ctx, `SELECT usage_source,activation_id::text,publication_review_id IS NOT NULL
		FROM public.quote_usage_evidence WHERE quote_id=$1`, quote.ID).Scan(&source, &activation, &historic))
	if source != "activation_contract" || activation != contract.ID || historic {
		t.Fatal("incorrect provenance")
	}
	must("rollback", tx.Rollback(ctx))
	var exists bool
	must("verify no seed remains", pool.QueryRow(ctx, `SELECT EXISTS(SELECT 1 FROM public.model_offerings WHERE id=$1)`, offering).Scan(&exists))
	if exists {
		t.Fatal("rollback fixture was persisted")
	}
}
