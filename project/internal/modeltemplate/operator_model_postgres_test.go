package modeltemplate

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"ai-drama-studio-server/internal/models"
	"ai-drama-studio-server/internal/pricing"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

// TestOperatorModelConfigurationPG requires the disposable in-memory PGlite
// harness; it does not honor production database environment variables.
func TestOperatorModelConfigurationPG(t *testing.T) {
	dir := os.Getenv("MODEL_CURRENT_TEST_SOCKET_DIR")
	if dir == "" {
		t.Skip("run scripts/check-model-current-configuration.mjs")
	}
	info, err := os.Stat(dir)
	if err != nil || !filepath.IsAbs(dir) || !strings.HasPrefix(filepath.Base(dir), "model-current-") || !info.IsDir() || info.Mode().Perm() != 0700 {
		t.Fatal("expected a private disposable socket directory")
	}
	ctx, cancel := context.WithTimeout(t.Context(), 20*time.Second)
	defer cancel()
	config, err := pgxpool.ParseConfig("postgres://postgres@localhost/postgres?sslmode=disable&pool_max_conns=1")
	if err != nil {
		t.Fatal(err)
	}
	config.ConnConfig.Host = dir
	pool, err := pgxpool.NewWithConfig(ctx, config)
	if err != nil {
		t.Fatal(err)
	}
	defer pool.Close()
	var marker bool
	if err := pool.QueryRow(ctx, `SELECT true FROM model_current_test_marker`).Scan(&marker); err != nil || !marker {
		t.Fatalf("not the isolated database: %v", err)
	}
	const operator = "95000000-0000-4000-8000-000000000001"
	const scope = "channel:disposable-first-save"
	store := models.NewCatalogStore(pool).WithAICostPriceMultiplier("1").WithAICostBillingDefaults("1", 500000, "1").WithAICostVisibility(func(context.Context, string, string) error { return nil })
	service := New(pool).PlatformOnly()
	manual := func(model string) *models.ManualAICostModel {
		return &models.ManualAICostModel{ModelID: model, Protocol: "openai_images", BillingGroup: "g", MarkupPercent: "0", UpstreamUSD: "1", BillingUnit: pricing.Request}
	}
	imageTemplate := func(model string) Template {
		return Template{SchemaVersion: 1, ModelID: model, Capabilities: []Capability{{ID: "image_generation", Label: "图片生成", Adapter: "openai_image",
			Parameters: []Field{{Name: "prompt", Type: "text", Label: "提示词"}}}}}
	}
	// Simulate failure at the final write, after receipt and offering creation.
	// Neither preliminary write may survive the rollback.
	if _, err = pool.Exec(ctx, `CREATE FUNCTION fail_disposable_model_save() RETURNS trigger LANGUAGE plpgsql AS $$
		BEGIN RAISE EXCEPTION 'fixture: deliberate final save failure'; END $$;
		CREATE TRIGGER fail_disposable_model_save BEFORE INSERT ON model_current_configurations
		FOR EACH ROW EXECUTE FUNCTION fail_disposable_model_save()`); err != nil {
		t.Fatal(err)
	}
	_, err = service.CreateOperatorModel(ctx, store, operator, scope, CreateOperatorModelInput{OperatorDeclared: manual("rollback-image"), Template: imageTemplate("")})
	if err == nil || !strings.Contains(err.Error(), "fixture: deliberate final save failure") {
		t.Fatalf("expected deliberate final write rollback, got %v", err)
	}
	var offerings, receipts int
	if err = pool.QueryRow(ctx, `SELECT (SELECT count(*) FROM model_offerings WHERE upstream_model_id='rollback-image'),
		(SELECT count(*) FROM model_source_receipts WHERE source_scope=$1)`, scope).Scan(&offerings, &receipts); err != nil || offerings != 0 || receipts != 0 {
		t.Fatalf("failed save left offering=%d receipt=%d: %v", offerings, receipts, err)
	}
	if _, err = pool.Exec(ctx, `DROP TRIGGER fail_disposable_model_save ON model_current_configurations`); err != nil {
		t.Fatal(err)
	}
	input := CreateOperatorModelInput{OperatorDeclared: manual("private-image"), Template: imageTemplate("")}
	created, err := service.CreateOperatorModel(ctx, store, operator, scope, input)
	if err != nil || created.View.Revision != 1 || created.View.PricingRule == nil || created.View.PricingRule.PerRequest != "1.000000" || !created.View.SupportsMarkupEdit {
		t.Fatalf("first save = %+v, %v", created.View, err)
	}
	if _, err = service.CreateOperatorModel(ctx, store, operator, scope, input); !errors.Is(err, models.ErrPriceDraftConflict) {
		t.Fatalf("duplicate first save did not conflict: %v", err)
	}
	draft, err := service.Read(ctx, created.PublicModelID)
	if err != nil || draft.Version != 1 || draft.CurrentConfigurationToken != created.Configuration.Token {
		t.Fatalf("current template read = %+v, %v", draft, err)
	}
	target := models.ConfiguredConnectivityTarget{ModelID: created.PublicModelID, Scope: scope, TemplateVersion: draft.Version,
		CurrentConfigurationToken: draft.CurrentConfigurationToken, Endpoint: "image_generation", Wire: "openai_images",
		Mapping: []byte(`{"mode":"image_generation"}`), Parameters: []byte(`{"n":1,"size":"1024x1024"}`)}
	if err = pgx.BeginFunc(ctx, pool, func(tx pgx.Tx) error {
		return models.BeginConfiguredConnectivityAttempt(ctx, tx, target, operator, "first-model-probe")
	}); err != nil {
		t.Fatalf("unable to reserve current probe: %v", err)
	}
	markup, description := "25", "适合创意设计"
	updated, err := service.UpdateOperatorModel(ctx, operator, created.PublicModelID, UpdateOperatorModelInput{
		ExpectedRevision: 1, ExpectedStatus: "draft", Template: draft.Template, MarkupPercent: &markup, PublicDescription: &description,
	})
	if err != nil || updated.Revision != 2 || updated.PricingRule.PerRequest != "1.250000" || updated.PublicDescription != description {
		t.Fatalf("edit = %+v, %v", updated, err)
	}
	verifyListing := func(wantStatus string, wantCanPublish bool, revision int64) {
		t.Helper()
		items, err := store.ListOperatorOfferings(ctx, operator, time.Now())
		if err != nil {
			t.Fatal(err)
		}
		for _, item := range items {
			if item.OfferingID != created.View.OfferingID {
				continue
			}
			if item.Status != wantStatus || item.CurrentConfigurationRevision != revision || item.PriceVersionID != "" || !item.PriceReady || item.CanPublish != wantCanPublish {
				t.Fatalf("listing returned stale or unsafe configuration: %+v", item)
			}
			return
		}
		t.Fatal("saved offering missing from listings")
	}
	verifyListing("draft", true, 2)
	if err = store.SetOperatorOfferingEnabled(ctx, operator, created.View.OfferingID, true); err != nil {
		t.Fatal(err)
	}
	verifyListing("published", false, 2)
	live, err := models.ReadActivation(ctx, pool, created.PublicModelID, time.Now())
	if err != nil || !live.CurrentConfiguration || live.Price.Rule.PerRequest != "1.250000" {
		t.Fatalf("published model not reading current rule: %+v %v", live.Price.Rule, err)
	}
	public, err := models.NewPublicStore(pool).FindPublic(ctx, "", nil, time.Now(), created.PublicModelID)
	if err != nil || public.Description != description {
		t.Fatalf("current public model missing saved description: %+v %v", public, err)
	}
	const buyer = "95000000-0000-4000-8000-000000000002"
	if _, err = pool.Exec(ctx, `INSERT INTO users(id,account,account_normalized,password_hash) VALUES ($1,'buyerfixture','buyerfixture','fixture')`, buyer); err != nil {
		t.Fatal(err)
	}
	makeQuote := func() (models.ModelQuote, error) {
		var quote models.ModelQuote
		err := pgx.BeginFunc(ctx, pool, func(tx pgx.Tx) error {
			var locked string
			if err := tx.QueryRow(ctx, `SELECT id::text FROM model_offerings WHERE id=$1 FOR SHARE`, created.View.OfferingID).Scan(&locked); err != nil {
				return err
			}
			contract, _, _, err := models.ReadReservationQuoteModel(ctx, tx, created.PublicModelID, time.Now())
			if err != nil {
				return err
			}
			parameters := make(map[string]any)
			for field, spec := range contract.AllowedParameters {
				if spec.Maximum > 0 {
					parameters[field] = max(spec.Minimum, 1)
				} else {
					parameters[field] = spec.Values[0]
				}
			}
			raw, err := json.Marshal(parameters)
			if err != nil {
				return err
			}
			quote, err = models.CreateReviewedQuoteTx(ctx, tx, buyer, "", locked, created.PublicModelID, raw, time.Now())
			return err
		})
		return quote, err
	}
	quote, err := makeQuote()
	if err != nil || quote.QuotedPoints != "1.250000" {
		t.Fatalf("quote did not use saved current price: %+v %v", quote, err)
	}
	newMarkup := "50"
	if saved, err := service.UpdateOperatorModel(ctx, operator, created.PublicModelID, UpdateOperatorModelInput{
		ExpectedRevision: 2, ExpectedStatus: "published", Template: draft.Template, MarkupPercent: &newMarkup,
	}); err != nil || saved.Status != "published" || saved.Revision != 3 {
		t.Fatalf("live save failed: %+v %v", saved, err)
	}
	verifyListing("published", false, 3)
	if newerQuote, err := makeQuote(); err != nil || newerQuote.QuotedPoints != "1.500000" {
		t.Fatalf("new quote not using live price: %+v %v", newerQuote, err)
	}
	var previousPoints string
	if err := pool.QueryRow(ctx, `SELECT quoted_points::text FROM quotes WHERE id=$1`, quote.ID).Scan(&previousPoints); err != nil || previousPoints != "1.250000" {
		t.Fatalf("previous quote was changed: %q %v", previousPoints, err)
	}
	if err = store.SetOperatorOfferingEnabled(ctx, operator, created.View.OfferingID, false); err != nil {
		t.Fatal(err)
	}
	verifyListing("unpublished", true, 3)
	if err = models.FinishConfiguredConnectivityAttempt(ctx, pool, target, "first-model-probe", "passed"); err != nil {
		t.Fatalf("in-flight superseded probe cannot finish: %v", err)
	}
	var probeStatus string
	if err = pool.QueryRow(ctx, `SELECT public.model_execution_connectivity_status($1,'image_generation','openai_images',$2,NULL,clock_timestamp())`,
		created.PublicModelID, scope).Scan(&probeStatus); err != nil || probeStatus != "stale" {
		t.Fatalf("superseded receipt status=%q: %v", probeStatus, err)
	}
	var legacyPrices, legacyTemplates int
	if err = pool.QueryRow(ctx, `SELECT (SELECT count(*) FROM price_versions WHERE offering_id=$1),
		(SELECT count(*) FROM model_capability_template_versions WHERE offering_id=$1)`, created.View.OfferingID).Scan(&legacyPrices, &legacyTemplates); err != nil || legacyPrices != 0 || legacyTemplates != 0 {
		t.Fatalf("appended legacy rows: %d/%d %v", legacyPrices, legacyTemplates, err)
	}
	const catalogScope = "channel:catalog-disposable"
	const catalogPayload = `{"success":true,"data":{"catalog_version":"fixture-catalog","models":[{"model_name":"catalog-image","model_type":"image","quota_type":1,"model_price":1,"group_ratios":{"g":1},"enable_groups":["g"],"supported_endpoint_types":["image-generation"]}]}}`
	snapshot, err := models.ImportAICostSnapshot([]byte(catalogPayload), catalogScope, time.Now())
	if err != nil {
		t.Fatal(err)
	}
	snapshotID, err := store.SaveSnapshot(ctx, snapshot)
	if err != nil {
		t.Fatal(err)
	}
	catalogInput := CreateOperatorModelInput{CatalogPrice: &models.PriceDraftInput{SnapshotID: snapshotID, ModelID: "catalog-image", Capability: "image_generation", MarkupPercent: &markup}, Template: imageTemplate("")}
	// The catalog quote does not define this field. The operator may save it
	// for diagnostics without adding an unpriced input to the public quote.
	catalogInput.Template.Capabilities[0].Parameters = append(catalogInput.Template.Capabilities[0].Parameters, Field{Name: "size", Type: "enum", Label: "尺寸", Options: []string{"512x512", "1024x1024"}})
	if saved, err := service.CreateOperatorModel(ctx, store, operator, catalogScope, catalogInput); err != nil || saved.View.PricingRule.PerRequest != "1.250000" ||
		len(saved.View.Template.Capabilities[0].Parameters) != 2 || strings.Contains(string(saved.Configuration.PublicParameters), `"size"`) {
		t.Fatalf("catalog first save = %+v, %v", saved.View, err)
	}
	// Legacy execution receipts keep their template FK and lifecycle.
	if _, err := pool.Exec(ctx, `INSERT INTO model_capability_template_versions(model_id,version,specification,created_by)
		VALUES ('old-probe-model',1,'{"schema_version":1,"model_id":"old-probe-model","capabilities":[{"id":"text_chat","adapter":"openai_chat"}]}',$1)`, operator); err != nil {
		t.Fatal(err)
	}
	legacyTarget := models.ConfiguredConnectivityTarget{ModelID: "old-probe-model", Scope: models.AICostPrimaryScope,
		TemplateVersion: 1, Endpoint: "chat", Wire: "openai_chat", Mapping: []byte(`{"mode":"text_chat"}`), Parameters: []byte(`{"max_output_tokens":16}`)}
	if err = pgx.BeginFunc(ctx, pool, func(tx pgx.Tx) error {
		return models.BeginConfiguredConnectivityAttempt(ctx, tx, legacyTarget, operator, "legacy-model-probe")
	}); err != nil {
		t.Fatalf("legacy probe insert after v69: %v", err)
	}
	if err = models.FinishConfiguredConnectivityAttempt(ctx, pool, legacyTarget, "legacy-model-probe", "failed"); err != nil {
		t.Fatalf("legacy probe finish after v69: %v", err)
	}
	var oldModel string
	var oldVersion int
	if err = pool.QueryRow(ctx, `SELECT legacy_model_id,legacy_template_version FROM model_execution_probe_attempts WHERE receipt_id='legacy-model-probe'`).
		Scan(&oldModel, &oldVersion); err != nil || oldModel != legacyTarget.ModelID || oldVersion != 1 {
		t.Fatalf("historical receipt lost legacy FK keys: %q/%d (%v)", oldModel, oldVersion, err)
	}

	// Simulate an existing historical revision under a model that now has a
	// current row, as after backfill. The compatibility GET/PUT use this service.
	oldTemplate := imageTemplate(created.PublicModelID)
	oldTemplate.Capabilities[0].Label = "历史标记：不应从兼容读取接口返回"
	if _, err := pool.Exec(ctx, `INSERT INTO model_capability_template_versions(model_id,version,specification,created_by,offering_id)
		VALUES ($1,1,$2,$3,$4)`, created.PublicModelID, oldTemplate, operator, created.View.OfferingID); err != nil {
		t.Fatal(err)
	}
	compatibility, err := service.Read(ctx, created.PublicModelID)
	if err != nil || compatibility.Version != 3 || compatibility.Template.Capabilities[0].Label != updated.Template.Capabilities[0].Label {
		t.Fatalf("compatibility read returned historical template: %+v, %v", compatibility, err)
	}
	if _, err := service.SaveWithStatus(ctx, operator, compatibility.Version, "draft", compatibility.Template); !errors.Is(err, ErrConflict) {
		t.Fatalf("compatibility API appended history after cutover: %v", err)
	}
	if _, err := pool.Exec(ctx, `UPDATE model_current_configurations SET specification=NULL WHERE offering_id=$1`, created.View.OfferingID); err != nil {
		t.Fatal(err)
	}
	compatibility, err = service.Read(ctx, created.PublicModelID)
	if err != nil || compatibility.Source != "empty" || len(compatibility.Template.Capabilities) != 0 {
		t.Fatalf("empty current configuration leaked historical template: %+v, %v", compatibility, err)
	}
	if err = store.RemoveOperatorDraft(ctx, operator, created.View.OfferingID); err != nil {
		t.Fatal(err)
	}
	var archivedConfig bool
	if err = pool.QueryRow(ctx, `SELECT EXISTS(SELECT 1 FROM model_current_configurations WHERE offering_id=$1)`, created.View.OfferingID).Scan(&archivedConfig); err != nil || archivedConfig {
		t.Fatalf("archived configuration still present: %v (%v)", archivedConfig, err)
	}
	replacement, err := service.CreateOperatorModel(ctx, store, operator, scope, input)
	if err != nil || replacement.View.OfferingID == created.View.OfferingID || replacement.PublicModelID == created.PublicModelID || replacement.Template.Template.ModelID != replacement.PublicModelID {
		t.Fatalf("re-add did not create a distinct consistent identity: %+v (%v)", replacement.View, err)
	}

	// Seed a historical price-only draft using existing receipt/pin guards.
	// This represents a record written by the old app before the new routes.
	const legacyOffering = "95000000-0000-4000-8000-000000000002"
	const legacyPrice = "95000000-0000-4000-8000-000000000003"
	const legacyReceipt = "95000000-0000-4000-8000-000000000004"
	const legacyScope = "channel:legacy-disposable"
	const legacyUpstream = "legacy-adopt-image"
	const legacySpec = `{"model_name":"legacy-adopt-image","model_type":"image","enable_groups":["g"],"supported_endpoint_types":["image-generation"],"group_ratios":{"g":1},"quota_type":1,"model_price":1,"billing_source":"manual"}`
	legacyID := models.ChannelModelID(legacyScope, legacyUpstream)
	if _, err := pool.Exec(ctx, `INSERT INTO model_source_receipts(id,source_scope,catalog_version,fetch_status,fetched_at,manual_spec_digest)
		VALUES ($1,$2,'operator-manual-aicost-v1','succeeded',clock_timestamp(),sha256(convert_to(($3::jsonb)::text,'UTF8')))`, legacyReceipt, legacyScope, legacySpec); err != nil {
		t.Fatal(err)
	}
	if _, err := pool.Exec(ctx, `INSERT INTO model_offerings(id,upstream_snapshot_id,public_model_id,upstream_model_id,display_name,capability,channel_scope,created_by,updated_by)
		VALUES ($1,$2,$3,$4,$4,'image_generation',$5,$6,$6)`, legacyOffering, legacyReceipt, legacyID, legacyUpstream, legacyScope, operator); err != nil {
		t.Fatal(err)
	}
	if _, err := pool.Exec(ctx, `INSERT INTO price_versions(id,offering_id,version_no,billing_unit,pricing_rule,upstream_reference,currency_or_unit,effective_at,created_by)
		VALUES ($1,$2,1,'request','{"unit":"request","per_request":"1"}',jsonb_build_object('provider','aicost','snapshot_id',$3::text,
		'catalog_version','operator-manual-aicost-v1','model_id',$4::text,'group','g','price_multiplier','1','upstream_spec',$5::jsonb,
		'aicost_billing','{"markup_percent":"0","group":"g","quota_per_usd":500000,"points_per_usd":"1"}'::jsonb),
		'points',clock_timestamp(),$6)`, legacyPrice, legacyOffering, legacyReceipt, legacyUpstream, legacySpec, operator); err != nil {
		t.Fatal(err)
	}
	if _, err := pool.Exec(ctx, `DROP TABLE public.upstream_catalog_snapshots,public.model_import_defaults RESTRICT`); err != nil {
		t.Fatal(err)
	}
	legacyView, err := service.ReadOperatorModel(ctx, legacyID)
	if err != nil || legacyView.Revision != 0 || legacyView.LegacyPriceVersionID != legacyPrice || !legacyView.SupportsMarkupEdit {
		t.Fatalf("legacy draft read adopted or lost price: %+v %v", legacyView, err)
	}
	adopt := UpdateOperatorModelInput{ExpectedStatus: "draft", LegacyPriceVersionID: legacyReceipt, Template: imageTemplate(legacyID), MarkupPercent: &markup}
	if _, err = service.UpdateOperatorModel(ctx, operator, legacyID, adopt); !errors.Is(err, ErrConflict) {
		t.Fatalf("accepted mismatched legacy price token: %v", err)
	}
	adopt.LegacyPriceVersionID = legacyPrice
	adopted, err := service.UpdateOperatorModel(ctx, operator, legacyID, adopt)
	if err != nil || adopted.Revision != 1 || adopted.LegacyPriceVersionID != "" || adopted.PricingRule.PerRequest != "1.250000" {
		t.Fatalf("exact legacy draft adoption without catalog = %+v, %v", adopted, err)
	}
	if _, err = service.UpdateOperatorModel(ctx, operator, legacyID, adopt); !errors.Is(err, ErrConflict) {
		t.Fatalf("already adopted model accepted stale legacy token: %v", err)
	}
}
