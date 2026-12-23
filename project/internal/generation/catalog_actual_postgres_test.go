package generation

import (
	"encoding/json"
	"errors"
	"os"
	"strings"
	"testing"
	"time"

	"ai-drama-studio-server/internal/models"
	"ai-drama-studio-server/internal/pricing"
	"github.com/jackc/pgx/v5"
)

func TestActualCatalogTextAdmissionAndLedgerPostgres(t *testing.T) {
	socket := os.Getenv("ACTUAL_CATALOG_TEST_SOCKET_DIR")
	if socket == "" {
		t.Skip("ACTUAL_CATALOG_TEST_SOCKET_DIR not configured")
	}
	ctx, pool := freshGenerationFixtureDB(t, socket)
	const user, key, offering = testUser, testKey, testOffering
	const snapshot = "b770ff00-0000-4000-8000-000000000005"
	const operator = "b770ff00-0000-4000-8000-000000000003"
	const model, callName = "actual-catalog-fixture", "actual-catalog-public"
	const spec = `{"model_name":"actual-catalog-fixture","model_type":"language","quota_type":1,"model_price":3.8,"enable_groups":["fixture"],"group_ratios":{"fixture":1}}`
	const rule = `{"unit":"request","per_request":"4.560000"}`
	const constraints = `{"activation_max_output_tokens":1024,"platform_text_config_version":1,"text_wire_protocols":["openai_chat"],"aicost_billing":{"group":"fixture","quota_per_usd":500000}}`
	exec := func(query string, args ...any) {
		t.Helper()
		if _, err := pool.Exec(ctx, query, args...); err != nil {
			t.Fatal(err)
		}
	}
	observedAt := time.Now().UTC()
	withdrawal, err := models.ImportAICostSnapshot([]byte(`{"success":true,"data":{"catalog_version":"actual-fixture-withdrawal","models":[{"model_name":"actual-catalog-fixture","model_type":"language","quota_type":1,"model_price":null,"enable_groups":["fixture"]}]}}`), models.AICostPrimaryScope, observedAt)
	if err != nil {
		t.Fatal(err)
	}
	withdrawalID, err := models.NewCatalogStore(pool).SaveSnapshot(ctx, withdrawal)
	if err != nil {
		t.Fatal(err)
	}
	rawSource, err := json.Marshal(models.PriceSource{Provider: "aicost", SnapshotID: snapshot, ModelID: model, Group: "fixture", CatalogVersion: "operator-manual-aicost-v1",
		Specification: json.RawMessage(spec), PriceMultiplier: "1.2", BillingMode: models.BillingProviderLedger,
		AICostBilling: &models.AICostBilling{Group: "fixture", QuotaPerUSD: 500000, PointsPerUSD: "1", MarkupPercent: "20"},
		CatalogActualOnly: &models.AICostCatalogActualBasis{ReceiptID: withdrawalID, Scope: models.AICostPrimaryScope, Group: "fixture", ModelID: model,
			CatalogVersion: withdrawal.CatalogVersion, ObservedAt: observedAt}})
	if err != nil {
		t.Fatal(err)
	}
	exec(`INSERT INTO public.users(id,account,account_normalized,password_hash) VALUES($1,'actualfixture','actualfixture','fixture')`, user)
	exec(`INSERT INTO public.wallets(user_id,available_points) VALUES ($1,0.5)`, user)
	exec(`INSERT INTO public.api_keys(id,user_id,alias,key_prefix,secret_hash,model_access_mode,points_limit) VALUES ($1,$2,'fixture','p1',decode('01','hex'),'all',0.5)`, key, user)
	exec(`INSERT INTO public.operators(id,account,account_normalized,password_hash) VALUES($1,'actualops','actualops','fixture')`, operator)
	exec(`INSERT INTO public.model_source_receipts(id,source_scope,fetch_status,fetched_at,catalog_version,manual_spec_digest)
		VALUES($1,'primary-token','succeeded',clock_timestamp(),'operator-manual-aicost-v1',sha256(convert_to($2::jsonb::text,'UTF8')))`, snapshot, spec)
	exec(`INSERT INTO public.model_offerings(id,upstream_model_id,upstream_snapshot_id,display_name,capability,channel_scope,created_by,updated_by)
		VALUES($1,$2,$3,'Actual billing fixture','text','primary-token',$4,$4)`, offering, model, snapshot, operator)
	exec(`INSERT INTO public.model_public_call_names(call_name,offering_id,is_primary) VALUES ($1,$2,true)`, callName, offering)
	exec(`INSERT INTO public.model_current_configurations(offering_id,billing_unit,pricing_rule,upstream_reference,verified_channel_scope,
		endpoint_type,execution_constraints,public_parameters,public_price_rule,max_points,updated_by)
		VALUES($1,'request',$2,$3,'primary-token','chat',$4,'{"max_output_tokens":1024}','按实际账单结算',0,$5)`, offering, rule, rawSource, constraints, operator)
	exec(`UPDATE public.model_offerings SET status='published',published_at=clock_timestamp() WHERE id=$1`, offering)
	publicStore := models.NewPublicStore(pool)
	public, err := publicStore.FindPublicByCallName(ctx, "", nil, time.Now(), callName)
	if err != nil || public.Price.Unit != "tiered" || public.Price.MaxPoints != "" || public.Price.TieredEstimate != nil || !strings.Contains(public.Price.Rule, "按实际账单结算") || len(public.API) == 0 {
		t.Fatalf("unquoted current Chat projection: %+v %v", public, err)
	}
	target, err := publicStore.ResolveAcceptedModel(ctx, callName)
	if err != nil || target.OfferingID != offering {
		t.Fatalf("fixture model resolution: %+v %v", target, err)
	}
	req := PostpayRequest{ReserveRequest: ReserveRequest{UserID: user, KeyID: key, IdempotencyKey: "actual-1", RequestFingerprint: strings.Repeat("a", 64), RequestParameters: []byte(`{}`)},
		ModelID: target.LegacyID, Capability: "text", Endpoint: "chat", AcceptedModel: target}
	var job PostpayJob
	if err := pgx.BeginFunc(ctx, pool, func(tx pgx.Tx) error {
		var err error
		job, err = (Store{}).AdmitPostpayTx(ctx, tx, req)
		return err
	}); err != nil {
		t.Fatal(err)
	}
	if job.Price.Rule.Unit != pricing.Request || job.QuotedUsage.Requests != 0 || job.UpstreamModel != model || !job.priceSource.UsesActualCatalogBilling() {
		t.Fatalf("admission changed execution or used the old quote: %+v", job)
	}
	var quoted, held, available string
	var noQuote bool
	if err := pool.QueryRow(ctx, `SELECT j.quoted_points::text,j.reserved_points::text,w.available_points::text,j.quote_id IS NULL
		FROM public.generation_jobs j JOIN public.wallets w ON w.user_id=j.user_id WHERE j.id=$1`, job.JobID).Scan(&quoted, &held, &available, &noQuote); err != nil || quoted != "0.000000" || held != "0.000000" || available != "0.500000" || !noQuote {
		t.Fatalf("unexpected admission accounting: %s %s %s %t %v", quoted, held, available, noQuote, err)
	}
	const upstreamRequest = "actual-upstream-fixture-1"
	exec(`UPDATE public.upstream_calls SET upstream_request_id=$1 WHERE id=$2`, upstreamRequest, job.CallID)
	settle := PostpaySettlementRequest{UserID: user, JobID: job.JobID, CallID: job.CallID,
		Evidence: &PostpayEvidence{Source: "upstream_log", UpstreamEventID: "wrong", ConsumeRaw: "0.4", RefundRaw: "0.1"}}
	var posted PostpaySettlementResult
	apply := func() error {
		return pgx.BeginFunc(ctx, pool, func(tx pgx.Tx) error {
			var err error
			posted, err = (Store{}).SettlePostpayTx(ctx, tx, settle)
			return err
		})
	}
	if err := apply(); !errors.Is(err, ErrEvidence) {
		t.Fatalf("wrong provider request accepted: %v", err)
	}
	settle.Evidence.UpstreamEventID = upstreamRequest
	if err := apply(); err != nil || posted.Status != Succeeded || posted.ChargedPoints.String() != "0.360000" {
		t.Fatalf("wrong charge: %+v %v", posted, err)
	}
	if err := apply(); err != nil || !posted.Replayed {
		t.Fatalf("settlement replay: %+v %v", posted, err)
	}
	var charges int
	var consumed string
	if err := pool.QueryRow(ctx, `SELECT w.available_points::text,k.consumed_points::text,
		(SELECT count(*) FROM public.wallet_ledger WHERE source_id=$2 AND entry_type='generation_charge')
		FROM public.wallets w JOIN public.api_keys k ON k.user_id=w.user_id WHERE w.user_id=$1`, user, job.JobID).Scan(&available, &consumed, &charges); err != nil || available != "0.140000" || consumed != "0.360000" || charges != 1 {
		t.Fatalf("wrong final wallet/Key accounting: %s %s %d %v", available, consumed, charges, err)
	}
}
