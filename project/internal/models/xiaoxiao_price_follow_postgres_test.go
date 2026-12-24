package models

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"ai-drama-studio-server/internal/pricing"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

func TestXiaoxiaoPriceFollowPG(t *testing.T) {
	dir := os.Getenv("MODEL_CURRENT_TEST_SOCKET_DIR")
	if dir == "" {
		t.Skip("run scripts/check-xiaoxiao-price-follow.mjs")
	}
	info, err := os.Stat(dir)
	if err != nil || !filepath.IsAbs(dir) || !strings.HasPrefix(filepath.Base(dir), "model-current-") || !info.IsDir() || info.Mode().Perm() != 0700 {
		t.Fatal("expected a private disposable socket directory")
	}
	ctx, cancel := context.WithTimeout(t.Context(), 20*time.Second)
	defer cancel()
	must := func(stage string, err error) {
		t.Helper()
		if err != nil {
			t.Fatalf("%s: %v", stage, err)
		}
	}
	config, err := pgxpool.ParseConfig("postgres://postgres@localhost/postgres?sslmode=disable&pool_max_conns=1")
	must("local DB config", err)
	config.ConnConfig.Host = dir
	pool, err := pgxpool.NewWithConfig(ctx, config)
	must("connect", err)
	defer pool.Close()
	var marker bool
	if err := pool.QueryRow(ctx, `SELECT true FROM model_current_test_marker`).Scan(&marker); err != nil || !marker {
		t.Fatalf("not the isolated database: %v", err)
	}
	const operator = "95000000-0000-4000-8000-000000000001"
	const outsider = "95000000-0000-4000-8000-000000000002"
	const offering = "95000000-0000-4000-8000-000000000003"
	const buyer = "95000000-0000-4000-8000-000000000004"
	_, err = pool.Exec(ctx, `INSERT INTO operators(id,account,account_normalized,password_hash) VALUES ($1,'followfixture','followfixture','test')`, operator)
	must("operator fixture", err)
	store := NewCatalogStore(pool)
	baseAt := time.Now().UTC().Truncate(time.Microsecond)
	rawPrice := func(rate string) []byte {
		return []byte(fmt.Sprintf(`{"currency":"CNY","count":2,"data":[{"id":"generic-image","category":"image","billing_mode":"per_request","endpoint":"/v1/images/generations","pricing_cny":"%s","parameters":{"model":"generic-image","prompt":"必填","n":"1","response_format":"url","size":"1024x1024"}},
			{"id":"unverified-image","category":"image","pricing_cny":"¥0.02/次"}]}`, rate))
	}
	save := func(raw []byte, offset time.Duration) (string, Snapshot) {
		t.Helper()
		snapshot, err := ImportXiaoxiaoSnapshot(raw, XiaoxiaoCatalogScope, baseAt.Add(offset))
		must("import snapshot", err)
		id, err := store.SaveSnapshot(ctx, snapshot)
		must("save snapshot", err)
		return id, snapshot
	}
	first := rawPrice("¥0.00439/次")
	boundID, snapshot := save(first, 0)
	initialSnapshot := snapshot
	must("observe price without any offering", store.ApplyXiaoxiaoCatalogPrices(ctx, boundID, snapshot, first))
	catalogEvidence, err := store.XiaoxiaoCatalogPriceEvidence(ctx, operator, boundID)
	must("read catalog price evidence", err)
	if len(catalogEvidence) != 2 || catalogEvidence["unverified-image"].RawPrice != "¥0.02/次" ||
		catalogEvidence["unverified-image"].BaseRule != nil || catalogEvidence["generic-image"].BaseRule == nil ||
		catalogEvidence["generic-image"].ExecutionProtocol != "openai_images" || catalogEvidence["unverified-image"].ExecutionProtocol != "" {
		t.Fatalf("unsupported listing should retain reference only: %+v", catalogEvidence)
	}
	var priorVersion string
	must("create verified fixed offering", pgx.BeginFunc(ctx, pool, func(tx pgx.Tx) error {
		_, err := tx.Exec(ctx, `INSERT INTO model_offerings(id,upstream_snapshot_id,upstream_model_id,display_name,capability,created_by,updated_by,channel_scope,status)
			VALUES ($1,$2,'generic-image','generic-image','image_generation',$3,$3,$4,'unpublished')`, offering, boundID, operator, XiaoxiaoCatalogScope)
		if err != nil {
			return err
		}
		current := CurrentConfiguration{OfferingID: offering}
		source, capability, err := xiaoxiaoCurrentPriceSource(ctx, tx, current)
		if err != nil {
			return err
		}
		next, err := xiaoxiaoOperatorTerms(source, capability, pricing.Rule{Unit: pricing.Request, PerRequest: "2.5"})
		if err != nil {
			return err
		}
		next.OfferingID = offering
		next.Specification = []byte(fmt.Sprintf(`{"schema_version":1,"model_id":%q,"operator_request_protocol":"openai_images","capabilities":[{"id":"image_generation","adapter":"openai_image","parameters":[{"name":"prompt","type":"text"}]}]}`, offering))
		next, err = PrepareEditableConfiguration(ctx, tx, current, next, true)
		if err != nil {
			return err
		}
		if _, err := WriteCurrentConfiguration(ctx, tx, operator, 0, next); err != nil {
			return err
		}
		priorVersion, _, err = readCatalogRepriceVersion(ctx, tx, offering)
		return err
	}))
	must("listing does not require a follow policy", store.SetOperatorOfferingEnabled(ctx, operator, offering, true))
	must("existing publication is not disturbed", store.SetOperatorOfferingEnabled(ctx, operator, offering, true))
	const unpriced = "95000000-0000-4000-8000-000000000099"
	_, err = pool.Exec(ctx, `INSERT INTO model_offerings(id,upstream_snapshot_id,upstream_model_id,display_name,capability,created_by,updated_by,channel_scope,status)
		VALUES ($1,$2,'unverified-image','unverified-image','image_generation',$3,$3,$4,'unpublished')`, unpriced, boundID, operator, XiaoxiaoCatalogScope)
	must("unpriced listing fixture", err)
	must("list without price or configuration", store.SetOperatorOfferingEnabled(ctx, operator, unpriced, true))
	if a, err := ReadActivationByOffering(ctx, pool, unpriced, time.Now()); err == nil {
		t.Fatalf("listing without a configured route unexpectedly admitted dispatch: %+v", a)
	}
	_, err = pool.Exec(ctx, `INSERT INTO users(id,account,account_normalized,password_hash) VALUES ($1,'followbuyer','followbuyer','test')`, buyer)
	must("buyer fixture", err)
	must("admit old job at fixed rate", pgx.BeginFunc(ctx, pool, func(tx pgx.Tx) error {
		_, err := tx.Exec(ctx, `INSERT INTO generation_jobs
			(id,user_id,offering_id,price_version_id,model_billing_snapshot,capability,status,idempotency_key,request_fingerprint,validated_parameters,quoted_points)
			SELECT gen_random_uuid(),$1,c.offering_id,c.price_version_id,jsonb_build_object('config_token',c.config_token,'max_points',c.max_points),
				'image_generation','submitting','old-fixed-job',repeat('a',64),'{}',2.5
			FROM model_current_configurations c WHERE c.offering_id=$2`, buyer, offering)
		return err
	}))
	get := func() XiaoxiaoPricePolicy {
		t.Helper()
		out, err := store.XiaoxiaoPricePolicy(ctx, operator, offering)
		must("get policy", err)
		return out
	}
	check := func(p XiaoxiaoPricePolicy, mode, status, rate string, seq int64) {
		t.Helper()
		if p.Mode != mode || p.Status != status || p.PricingRule == nil || p.PricingRule.PerRequest != rate || p.CatalogSequence != seq {
			t.Fatalf("unexpected policy: %+v", p)
		}
	}
	policy := get()
	check(policy, "fixed", "fixed", "2.5", 1)
	markup := "10"
	input := XiaoxiaoPricePolicyInput{MarkupPercent: &markup, ExpectedRevision: policy.Revision, ExpectedConfigToken: policy.ConfigToken}
	if _, err := store.SetXiaoxiaoPricePolicy(ctx, outsider, offering, input); !errors.Is(err, ErrCatalogForbidden) {
		t.Fatalf("non-operator was not denied: %v", err)
	}
	wrongToken := input
	wrongToken.ExpectedConfigToken = offering
	if _, err := store.SetXiaoxiaoPricePolicy(ctx, operator, offering, wrongToken); !errors.Is(err, ErrCurrentConfigurationConflict) {
		t.Fatalf("wrong CAS token was not rejected: %v", err)
	}
	policy, err = store.SetXiaoxiaoPricePolicy(ctx, operator, offering, input)
	must("enable follow", err)
	check(policy, "follow", "applied", "0.004829", 1)
	// Existing image offerings may have been frozen before the server added
	// the second default result hostname. Price follow must not widen that list.
	must("pin legacy result host", func() error {
		_, err := pool.Exec(ctx, `UPDATE model_current_configurations SET execution_constraints=jsonb_set(execution_constraints,'{result_hosts}','["api.xiaoxiao.lat"]') WHERE offering_id=$1`, offering)
		return err
	}())
	if _, err := store.SetXiaoxiaoPricePolicy(ctx, operator, offering, input); !errors.Is(err, ErrCurrentConfigurationConflict) {
		t.Fatalf("old CAS revision was not rejected: %v", err)
	}
	// A conflicting rate does not supersede the prior sale, even when the
	// canonical receipt changes because the execution basis is no longer clear.
	ambiguous := rawPrice("¥0.02/张（4K）")
	id, snapshot := save(ambiguous, time.Second)
	must("apply ambiguous observation", store.ApplyXiaoxiaoCatalogPrices(ctx, id, snapshot, ambiguous))
	policy = get()
	check(policy, "follow", "held", "0.004829", 2)
	if policy.Revision != input.ExpectedRevision+1 || policy.Reason != "price_unavailable" {
		t.Fatalf("hold should not change price revision: %+v", policy)
	}
	if err := store.ApplyXiaoxiaoCatalogPrices(ctx, boundID, initialSnapshot, first); !errors.Is(err, ErrCatalogSnapshotStale) {
		t.Fatalf("stale observation was not rejected: %v", err)
	}
	partial := []byte(strings.Replace(string(first), `"count":2`, `"count":2,"partial":true`, 1))
	if err := store.ApplyXiaoxiaoCatalogPrices(ctx, id, snapshot, partial); !errors.Is(err, ErrCatalogCoverageUnverified) {
		t.Fatalf("partial raw observation was not rejected: %v", err)
	}
	must("record failed fetch", store.RecordCatalogSyncFailure(ctx, XiaoxiaoCatalogScope, baseAt.Add(2*time.Second)))
	if policy := get(); policy.Reason != "catalog_not_current" || policy.CostReference != nil {
		t.Fatalf("failed fetch did not invalidate reference: %+v", policy)
	}
	pending := get()
	var countBefore, countAfter int
	var versionBefore, versionAfter, executionBefore, executionAfter string
	priceIdentity := func(count *int, version, execution *string) {
		t.Helper()
		must("read unchanged execution and price", pool.QueryRow(ctx, `SELECT
			(SELECT count(*) FROM price_versions WHERE offering_id=c.offering_id),price_version_id::text,execution_constraints::text
			FROM model_current_configurations c WHERE offering_id=$1`, offering).Scan(count, version, execution))
	}
	priceIdentity(&countBefore, &versionBefore, &executionBefore)
	newMarkup := "20"
	pendingEdit := XiaoxiaoPricePolicyInput{MarkupPercent: &newMarkup, ExpectedRevision: pending.Revision,
		ExpectedConfigToken: pending.ConfigToken, ExpectedCatalogSequence: pending.CatalogSequence - 1}
	if _, err := store.SetXiaoxiaoPricePolicy(ctx, operator, offering, pendingEdit); !errors.Is(err, ErrCatalogSnapshotStale) {
		t.Fatalf("stale supplied sequence must fail even on a policy-only save: %v", err)
	}
	pendingEdit.ExpectedCatalogSequence = pending.CatalogSequence
	policy, err = store.SetXiaoxiaoPricePolicy(ctx, operator, offering, pendingEdit)
	must("save pending markup without a current price observation", err)
	check(policy, "follow", "held", "0.004829", 2)
	if policy.Revision != pending.Revision+1 || policy.ConfigToken == pending.ConfigToken || policy.MarkupPercent != "20" ||
		policy.PinnedCostReference == nil || policy.PinnedCostReference.PerRequest != "0.00439" || !policy.CanSetMarkup || policy.CanApplyMarkup {
		t.Fatalf("pending edit changed price, basis, or edit readiness: %+v", policy)
	}
	priceIdentity(&countAfter, &versionAfter, &executionAfter)
	if countAfter != countBefore || versionAfter != versionBefore || executionAfter != executionBefore {
		t.Fatal("pending edit touched immutable price or execution")
	}
	catalogEvidence, err = store.XiaoxiaoCatalogPriceEvidence(ctx, operator, boundID)
	must("read stale catalog price evidence", err)
	if len(catalogEvidence) != 0 {
		t.Fatalf("stale catalog exposed as current: %+v", catalogEvidence)
	}
	changed := []byte(strings.Replace(string(rawPrice("¥0.01/次")), `"currency":"CNY"`, `"currency":"CNY","catalog_version":"new-catalog-v2"`, 1))
	id, snapshot = save(changed, 3*time.Second)
	if id == boundID {
		t.Fatal("fixture must observe a different catalog receipt")
	}
	must("apply recovered observation", store.ApplyXiaoxiaoCatalogPrices(ctx, id, snapshot, changed))
	policy = get()
	check(policy, "follow", "applied", "0.012", 3)
	var retainedResultHosts string
	must("read retained result host", pool.QueryRow(ctx, `SELECT (execution_constraints->'result_hosts')::text FROM model_current_configurations WHERE offering_id=$1`, offering).Scan(&retainedResultHosts))
	if retainedResultHosts != `["api.xiaoxiao.lat"]` {
		t.Fatalf("automatic price update widened the saved result policy: %s", retainedResultHosts)
	}
	if policy.CatalogSnapshotID != id || policy.CostReference == nil || policy.CostReference.PerRequest != "0.01" {
		t.Fatalf("operator evidence did not advance to the new catalog while retaining the original price origin: %+v", policy)
	}
	must("ignore duplicate observation", store.ApplyXiaoxiaoCatalogPrices(ctx, id, snapshot, changed))
	check(get(), "follow", "applied", "0.012", 3)
	id, snapshot = save(changed, 4*time.Second)
	must("new observation with equivalent terms", store.ApplyXiaoxiaoCatalogPrices(ctx, id, snapshot, changed))
	policy = get()
	check(policy, "follow", "unchanged", "0.012", 4)
	for _, fixedMarkup := range []*string{nil, &markup} {
		if _, err := store.SetXiaoxiaoPricePolicy(ctx, operator, offering, XiaoxiaoPricePolicyInput{
			Mode: "fixed", MarkupPercent: fixedMarkup, ExpectedRevision: policy.Revision, ExpectedConfigToken: policy.ConfigToken}); !errors.Is(err, ErrCatalogInput) {
			t.Fatalf("fixed write must be rejected: %v", err)
		}
	}
	id, snapshot = save(first, 5*time.Second)
	must("keep following after rejected write", store.ApplyXiaoxiaoCatalogPrices(ctx, id, snapshot, first))
	check(get(), "follow", "applied", "0.005268", 5)
	var versions, audits, oldVersionFound, oldBindingCount int
	must("immutable version and audit history", pool.QueryRow(ctx, `SELECT
		(SELECT count(*) FROM price_versions WHERE offering_id=$1),
		(SELECT count(*) FROM audit_events WHERE resource_id=$1 AND action='model.xiaoxiao_catalog_price_applied'),
		(SELECT count(*) FROM price_versions WHERE id=$2 AND pricing_rule->>'per_request'='2.5' AND retired_at IS NOT NULL),
		(SELECT count(*) FROM price_versions WHERE offering_id=$1 AND upstream_reference->>'snapshot_id'=$3
		AND billing_unit='request' AND verified_channel_scope=$4)`, offering, priorVersion, boundID, XiaoxiaoCatalogScope).
		Scan(&versions, &audits, &oldVersionFound, &oldBindingCount))
	if versions != 4 || audits != 2 || oldVersionFound != 1 || oldBindingCount != versions {
		t.Fatalf("unexpected history: versions=%d audits=%d old=%d bound=%d", versions, audits, oldVersionFound, oldBindingCount)
	}
	var oldJobPreserved bool
	must("old job retains its locked price", pool.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM generation_jobs j
		JOIN price_versions p ON p.id=j.price_version_id WHERE j.offering_id=$1 AND j.idempotency_key='old-fixed-job'
		AND j.price_version_id=$2 AND j.quoted_points=2.5 AND p.pricing_rule->>'per_request'='2.5'
		AND j.model_billing_snapshot->>'config_token'=$3)`, offering, priorVersion, input.ExpectedConfigToken).Scan(&oldJobPreserved))
	if !oldJobPreserved {
		t.Fatal("repricing changed the previously admitted job's billing evidence")
	}

	const textOffering = "95000000-0000-4000-8000-000000000005"
	textPrice := func(rate string) []byte {
		// A later complete catalog must still cover the prior image models.
		return []byte(strings.Replace(string(first), `"count":2,"data":[`, fmt.Sprintf(`"count":3,"data":[{"id":"generic-chat","category":"chat","billing_mode":"ratio","endpoint":"/v1/chat/completions","pricing_cny":%q,"parameters":{"model":"generic-chat","messages":"必填","stream":"true / false","max_tokens":"整数","temperature":"0-2"}},`, rate), 1))
	}
	observeText := func(rate string, offset time.Duration) string {
		t.Helper()
		raw := textPrice(rate)
		id, snapshot := save(raw, offset)
		must("observe chat tariff", store.ApplyXiaoxiaoCatalogPrices(ctx, id, snapshot, raw))
		return id
	}
	textReceipt := observeText("输入¥0.104/M · 输出¥0.52/M", 6*time.Second)
	must("create ordinary text draft", pgx.BeginFunc(ctx, pool, func(tx pgx.Tx) error {
		_, err := tx.Exec(ctx, `INSERT INTO model_offerings(id,upstream_snapshot_id,upstream_model_id,display_name,capability,created_by,updated_by,channel_scope,status)
			VALUES ($1,$2,'generic-chat','generic-chat','text',$3,$3,$4,'unpublished')`, textOffering, textReceipt, operator, XiaoxiaoCatalogScope)
		if err != nil {
			return err
		}
		current := CurrentConfiguration{OfferingID: textOffering}
		next := current
		next.Specification = []byte(fmt.Sprintf(`{"schema_version":1,"model_id":%q,"operator_request_protocol":"openai_chat","capabilities":[{"id":"text_chat","adapter":"openai_chat","parameters":[]}]}`, textOffering))
		_, err = WriteCurrentConfiguration(ctx, tx, operator, 0, next)
		return err
	}))
	readTextPolicy := func() XiaoxiaoPricePolicy {
		t.Helper()
		out, err := store.XiaoxiaoPricePolicy(ctx, operator, textOffering)
		must("get text policy", err)
		return out
	}
	setTextMarkup := func() XiaoxiaoPricePolicy {
		t.Helper()
		p := readTextPolicy()
		out, err := store.SetXiaoxiaoPricePolicy(ctx, operator, textOffering, XiaoxiaoPricePolicyInput{
			MarkupPercent: &markup, ExpectedRevision: p.Revision, ExpectedConfigToken: p.ConfigToken, ExpectedCatalogSequence: p.CatalogSequence,
		})
		must("explicit text markup", err)
		return out
	}
	checkTextSale := func(p XiaoxiaoPricePolicy, input, output string) {
		t.Helper()
		if p.PricingRule == nil || *p.PricingRule != (pricing.Rule{Unit: pricing.Token, Per1000000Input: input, Per1000000Output: output}) {
			t.Fatalf("unexpected sale: %+v (rule %+v)", p, p.PricingRule)
		}
	}
	checkTextSale(setTextMarkup(), "0.1144", "0.572")
	for _, invalid := range []string{
		`{"unit":"token","per_1000000_input":"0.104"}`,
		`{"unit":"token","per_1000000_input":"0.104","per_1000000_output":"0.52","per_1000_cache_read":"0"}`,
		`{"unit":"token","per_1000000_input":"0.104","per_1000000_output":0.52}`,
		`{"unit":"token","per_1000000_input":"0.104","per_1000000_output":"0.000000000000001"}`,
	} {
		var accepted bool
		must("check rejected SQL tariff shape", pool.QueryRow(ctx, `SELECT valid_xiaoxiao_catalog_price('text','token',$1::jsonb)`, invalid).Scan(&accepted))
		if accepted {
			t.Fatalf("SQL accepted invalid token tariff %s", invalid)
		}
	}
	must("publish two-rate model", store.SetOperatorOfferingEnabled(ctx, operator, textOffering, true))
	var textVersionBefore string
	must("read pinned statement source", pool.QueryRow(ctx, `SELECT p.id::text FROM model_current_configurations c
		JOIN price_versions p ON p.id=c.price_version_id WHERE c.offering_id=$1
		AND p.upstream_reference->>'billing_mode'='xiaoxiao_statement'
		AND p.upstream_reference->>'xiaoxiao_statement_markup_percent'='10'`, textOffering).Scan(&textVersionBefore))
	observeText("输入¥0.105/M · 输出¥0.52/M", 7*time.Second)
	textPolicy := readTextPolicy()
	checkTextSale(textPolicy, "0.1155", "0.572")
	if textPolicy.Status != "applied" {
		t.Fatalf("ordinary tariff should follow: %+v", textPolicy)
	}
	observeText("输入¥0.105/M · 输出¥0.52/M · 缓存读¥0.01/M · 缓存写¥0.2/M", 8*time.Second)
	heldText := readTextPolicy()
	checkTextSale(heldText, "0.1155", "0.572")
	if heldText.Status != "held" || heldText.Reason != "billing_unit_mismatch" || heldText.Revision != textPolicy.Revision {
		t.Fatalf("must not switch token bases automatically: %+v", heldText)
	}
	if switched := setTextMarkup(); switched.PricingRule == nil || switched.PricingRule.IsTwoRateToken() || switched.PricingRule.Per1000CacheWrite != "0.00022" {
		t.Fatalf("operator did not explicitly switch basis: %+v", switched)
	}
	// A tiered catalog rate remains unpublished until the explicit new model
	// contract is saved. The statement version displays only its base tier.
	rawTier := textPrice("输入¥0.104/M · 输出¥0.52/M | long_context: 输入¥1/M · 输出¥2/M")
	rawTier = []byte(strings.Replace(string(rawTier), `"billing_mode":"ratio"`, `"billing_mode":"tiered_expr"`, 1))
	tierID, tierSnapshot := save(rawTier, 9*time.Second)
	must("observe tiered display price", store.ApplyXiaoxiaoCatalogPrices(ctx, tierID, tierSnapshot, rawTier))
	markup = "25"
	checkTextSale(setTextMarkup(), "0.13", "0.65")
	var oldMarkup, newMarkupFrozen string
	must("accepted price source is independently immutable", pool.QueryRow(ctx, `SELECT old.upstream_reference->>'xiaoxiao_statement_markup_percent',
		current.upstream_reference->>'xiaoxiao_statement_markup_percent' FROM model_current_configurations c
		JOIN price_versions current ON current.id=c.price_version_id JOIN price_versions old ON old.id=$2
		WHERE c.offering_id=$1 AND current.id<>old.id AND old.retired_at IS NOT NULL`, textOffering, textVersionBefore).Scan(&oldMarkup, &newMarkupFrozen))
	if oldMarkup != "10" || newMarkupFrozen != "25" {
		t.Fatalf("statement markup not pinned: old=%q current=%q", oldMarkup, newMarkupFrozen)
	}
	public, err := NewPublicStore(pool).FindPublicByOffering(ctx, "", nil, time.Now(), textOffering)
	must("read public statement reference", err)
	if !public.Price.Provisional || public.Price.MaxPoints != "" || !strings.Contains(public.Price.Rule, "起步参考价") ||
		!strings.Contains(public.Price.Rule, "输入（含缓存） 0.13") || strings.Contains(public.Price.Rule, "25") {
		t.Fatalf("unsafe or missing provisional projection: %+v", public.Price)
	}
}
