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
	if err != nil || created.View.Status != "unpublished" || created.View.Revision != 1 || created.View.PricingRule == nil || created.View.PricingRule.PerRequest != "1.000000" || !created.View.SupportsMarkupEdit {
		t.Fatalf("first save = %+v, %v", created.View, err)
	}
	if created.PublicModelID != created.View.OfferingID || created.View.Template.ModelID != created.View.OfferingID {
		t.Fatalf("new saved models must not create a separate platform identity: %+v", created.View)
	}
	var legacyKey *string
	if err := pool.QueryRow(ctx, `SELECT historical_model_key FROM model_offerings WHERE id=$1`, created.View.OfferingID).Scan(&legacyKey); err != nil || legacyKey != nil {
		t.Fatalf("new model unexpectedly has a historical identity: %v (%v)", legacyKey, err)
	}
	var persistedModelID string
	if err := pool.QueryRow(ctx, `SELECT specification->>'model_id' FROM public.model_current_configurations WHERE offering_id=$1`, created.View.OfferingID).Scan(&persistedModelID); err != nil || persistedModelID != created.View.OfferingID {
		t.Fatalf("stored template must use the owning offering UUID: %q, %v", persistedModelID, err)
	}
	if _, err = service.CreateOperatorModel(ctx, store, operator, scope, input); !errors.Is(err, models.ErrPriceDraftConflict) {
		t.Fatalf("duplicate first save did not conflict: %v", err)
	}
	draft, err := service.Read(ctx, created.PublicModelID)
	if err != nil || draft.Version != 1 || draft.CurrentConfigurationToken != created.Configuration.Token {
		t.Fatalf("current template read = %+v, %v", draft, err)
	}
	probeDraft, err := ReadSavedProbeConfiguration(ctx, pool, created.View.OfferingID, true)
	if err != nil || probeDraft.Version != draft.Version || probeDraft.CurrentConfigurationToken != draft.CurrentConfigurationToken || probeDraft.Template.ModelID != created.View.OfferingID {
		t.Fatalf("probe template is not projected by offering UUID: %+v, %v", probeDraft, err)
	}
	markup, description := "25", "适合创意设计"
	updated, err := service.UpdateOperatorModel(ctx, operator, created.PublicModelID, UpdateOperatorModelInput{
		ExpectedRevision: 1, ExpectedConfigToken: created.Configuration.Token, ExpectedStatus: "unpublished", Template: draft.Template, MarkupPercent: &markup, PublicDescription: &description,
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
			if item.CallName != "private-image" || item.Status != wantStatus || item.CurrentConfigurationRevision != revision || item.PriceVersionID != "" || !item.PriceReady || item.CanPublish != wantCanPublish {
				t.Fatalf("listing returned stale or unsafe configuration: %+v", item)
			}
			return
		}
		t.Fatal("saved offering missing from listings")
	}
	verifyListing("unpublished", true, 2)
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
	storePublic := models.NewPublicStore(pool)
	allPublic, err := storePublic.ListPublic(ctx, "", nil, time.Now())
	if err != nil || len(allPublic) != 1 || allPublic[0].OfferingID != created.View.OfferingID {
		t.Fatalf("new offering missing from public discovery: %+v %v", allPublic, err)
	}
	accepted, err := storePublic.ResolveAcceptedModel(ctx, "private-image")
	if err != nil || accepted.OfferingID != created.View.OfferingID {
		t.Fatalf("new serving identity is not resolved by the saved call name: %+v %v", accepted, err)
	}
	if _, err := storePublic.ResolveAcceptedModel(ctx, created.View.OfferingID); !errors.Is(err, models.ErrPublicModelNotFound) {
		t.Fatalf("raw offering ID must not become a calling alias: %v", err)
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
	dualImage := imageTemplate(created.View.OfferingID)
	dualImage.Capabilities[0].Inputs = []MediaInput{{Name: "images", Label: "参考图片", MaxCount: 1, MaxBytes: 8 << 20, MIMETypes: []string{"image/png"}}}
	if saved, err := service.UpdateOperatorModel(ctx, operator, created.PublicModelID, UpdateOperatorModelInput{
		ExpectedRevision: 2, ExpectedConfigToken: updated.ConfigToken, ExpectedStatus: "published", Template: dualImage, MarkupPercent: &newMarkup,
	}); err != nil || saved.Status != "published" || saved.Revision != 3 {
		t.Fatalf("live save failed: %+v %v", saved, err)
	}
	verifyListing("published", false, 3)
	public, err = storePublic.FindPublic(ctx, "", nil, time.Now(), created.PublicModelID)
	if err != nil || len(public.API) != 2 || public.API[0].Endpoint != "/v1/images/generations" || public.API[1].Endpoint != "/v1/images/edits" {
		t.Fatalf("optional reference image did not publish both routes: %+v %v", public, err)
	}
	for _, mode := range []string{"image_generation", "image_edit", "video_generation"} {
		err := pgx.BeginFunc(ctx, pool, func(tx pgx.Tx) error {
			_, err := tx.Exec(ctx, `INSERT INTO generation_jobs
				(id,user_id,offering_id,price_version_id,model_billing_snapshot,capability,status,idempotency_key,request_fingerprint,validated_parameters,quoted_points)
				SELECT gen_random_uuid(),$1,c.offering_id,c.price_version_id,jsonb_build_object('config_token',c.config_token,'max_points',c.max_points),
					$3::text,'submitting','dual-image-' || $3::text,repeat('a',64),'{}',0
				FROM model_current_configurations c WHERE c.offering_id=$2`, buyer, created.View.OfferingID, mode)
			return err
		})
		if mode == "video_generation" {
			if err == nil || !strings.Contains(err.Error(), "job model snapshot requires matching current configuration") {
				t.Fatalf("unconfigured mode escaped admission: %v", err)
			}
		} else if err != nil {
			t.Fatalf("configured mode %s was rejected by database admission: %v", mode, err)
		}
	}
	if newerQuote, err := makeQuote(); err != nil || newerQuote.QuotedPoints != "1.500000" {
		t.Fatalf("new quote not using live price: %+v %v", newerQuote, err)
	}
	var previousPoints string
	if err := pool.QueryRow(ctx, `SELECT quoted_points::text FROM quotes WHERE id=$1`, quote.ID).Scan(&previousPoints); err != nil || previousPoints != "1.250000" {
		t.Fatalf("previous quote was changed: %q %v", previousPoints, err)
	}
	for i, change := range []struct {
		template           Template
		endpoint, protocol string
	}{
		{imageTemplate(created.View.OfferingID), "/v1/images/generations", "openai_images"},
		{dualImage, "/v1/images/edits", "openai_image_edit"},
	} {
		if change.protocol == "openai_image_edit" {
			change.template.Capabilities[0].Inputs[0].Required = true
		}
		current, err := service.ReadOperatorModel(ctx, created.View.OfferingID)
		if err != nil {
			t.Fatal(err)
		}
		saved, err := service.UpdateOperatorModel(ctx, operator, created.PublicModelID, UpdateOperatorModelInput{
			ExpectedRevision: current.Revision, ExpectedConfigToken: current.ConfigToken, ExpectedStatus: "published", Template: change.template,
		})
		if err != nil || saved.Status != "published" || saved.Revision != int64(4+i) || saved.RequestProtocol != change.protocol {
			t.Fatalf("live interface switch: %+v %v", saved, err)
		}
		model, err := storePublic.FindPublic(ctx, "", nil, time.Now(), created.PublicModelID)
		if err != nil || len(model.API) != 1 || model.API[0].Endpoint != change.endpoint || model.OfferingID != created.View.OfferingID {
			t.Fatalf("published interface did not switch on save: %+v %v", model, err)
		}
	}
	if err = store.SetOperatorOfferingEnabled(ctx, operator, created.View.OfferingID, false); err != nil {
		t.Fatal(err)
	}
	verifyListing("unpublished", true, 5)
	var priceVersions, legacyTemplates int
	if err = pool.QueryRow(ctx, `SELECT (SELECT count(*) FROM price_versions WHERE offering_id=$1),
		(SELECT count(*) FROM model_capability_template_versions WHERE offering_id=$1)`, created.View.OfferingID).Scan(&priceVersions, &legacyTemplates); err != nil || priceVersions != 3 || legacyTemplates != 0 {
		t.Fatalf("expected exactly three pricing terms and no legacy template rows: %d/%d %v", priceVersions, legacyTemplates, err)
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
	// The catalog quote does not define this field. The independent editor
	// may configure a supported size without changing a fixed request price.
	catalogInput.Template.Capabilities[0].Parameters = append(catalogInput.Template.Capabilities[0].Parameters, Field{Name: "size", Type: "enum", Label: "尺寸", Options: []string{"512x512", "1024x1024"}})
	if saved, err := service.CreateOperatorModel(ctx, store, operator, catalogScope, catalogInput); err != nil || saved.View.PricingRule.PerRequest != "1.250000" ||
		len(saved.View.Template.Capabilities[0].Parameters) != 2 || !strings.Contains(string(saved.Configuration.PublicParameters), `"size"`) {
		t.Fatalf("catalog first save = %+v, %v", saved.View, err)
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
	if err != nil || compatibility.Version != 5 || compatibility.Template.Capabilities[0].Label != updated.Template.Capabilities[0].Label {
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
	if _, err := pool.Exec(ctx, `UPDATE model_offerings SET public_description='historical downstream description' WHERE id=$1`, created.View.OfferingID); err != nil {
		t.Fatal(err)
	}
	if err = store.RemoveOperatorDraft(ctx, operator, created.View.OfferingID); err != nil {
		t.Fatal(err)
	}
	if _, err := service.Read(ctx, created.View.OfferingID); !errors.Is(err, ErrNotFound) {
		t.Fatalf("UUID lookup exposed a retired model's old template: %v", err)
	}
	var archivedConfig bool
	if err = pool.QueryRow(ctx, `SELECT EXISTS(SELECT 1 FROM model_current_configurations WHERE offering_id=$1)`, created.View.OfferingID).Scan(&archivedConfig); err != nil || archivedConfig {
		t.Fatalf("archived configuration still present: %v (%v)", archivedConfig, err)
	}
	var copyCleared bool
	if err = pool.QueryRow(ctx, `SELECT public_description IS NULL AND operator_public_description IS NULL FROM model_offerings WHERE id=$1`, created.View.OfferingID).Scan(&copyCleared); err != nil || !copyCleared {
		t.Fatalf("retired offering retained downstream copy: %v (%v)", copyCleared, err)
	}
	replacement, err := service.CreateOperatorModel(ctx, store, operator, scope, input)
	if err != nil || replacement.View.OfferingID != created.View.OfferingID || replacement.PublicModelID != created.PublicModelID || replacement.Template.Template.ModelID != replacement.PublicModelID || replacement.Configuration.Token == created.Configuration.Token {
		t.Fatalf("re-add did not preserve identity and create a fresh config token: %+v (%v)", replacement.View, err)
	}
	stale := UpdateOperatorModelInput{ExpectedRevision: 1, ExpectedStatus: "unpublished", ExpectedConfigToken: created.Configuration.Token, Template: created.Template.Template}
	if _, err := service.UpdateOperatorModel(ctx, operator, replacement.View.OfferingID, stale); !errors.Is(err, ErrConflict) {
		t.Fatalf("configuration removed and re-added at the same revision accepted the old token: %v", err)
	}
	stale.ExpectedConfigToken = ""
	if _, err := service.UpdateOperatorModel(ctx, operator, replacement.View.OfferingID, stale); !errors.Is(err, ErrInvalid) {
		t.Fatalf("UUID writes without a configuration token must not bypass the stale-edit guard: %v", err)
	}
	// The catalog calls this text; the operator explicitly chooses a video
	// interface. Its request price is evidence, not a route recommendation.
	interfaceSnapshot, err := models.ImportAICostSnapshot([]byte(`{"success":true,"data":{"catalog_version":"interfaces-fixture","models":[
		{"model_name":"declared-text","model_type":"language","enable_groups":["g"],"quota_type":1,"model_price":2,"group_ratios":{"g":1}},
		{"model_name":"no-price","model_type":"language","enable_groups":[]}]}}`), scope, time.Now())
	if err != nil {
		t.Fatal(err)
	}
	interfaceSnapshotID, err := store.SaveSnapshot(ctx, interfaceSnapshot)
	if err != nil {
		t.Fatal(err)
	}
	videoTemplate := Template{SchemaVersion: 1, Capabilities: []Capability{{ID: "video_generation", Label: "视频", Adapter: "aicost_video", Parameters: []Field{{Name: "prompt", Type: "text", Label: "提示词"}}}}}
	first, err := service.CreateOperatorModel(ctx, store, operator, scope, CreateOperatorModelInput{ModelID: "declared-text", RequestProtocol: "openai_videos", SnapshotID: interfaceSnapshotID, Template: videoTemplate})
	if err != nil || first.View.ModelType != "video" || first.View.RequestProtocol != "openai_videos" || first.View.PricingRule == nil || first.View.Status != "unpublished" || !first.Configuration.HasPublicationContract() {
		t.Fatalf("operator video choice did not beat the text suggestion: %+v, %v", first.View, err)
	}
	noPrice, err := service.CreateOperatorModel(ctx, store, operator, scope, CreateOperatorModelInput{ModelID: "no-price", RequestProtocol: "openai_videos", SnapshotID: interfaceSnapshotID, Template: videoTemplate})
	if err != nil || noPrice.View.PricingRule != nil || noPrice.View.RequestProtocol != "openai_videos" || noPrice.Configuration.HasPublicationContract() {
		t.Fatalf("unpriced draft guessed a price or failed to save: %+v, %v", noPrice.View, err)
	}
	if err := store.SetOperatorOfferingEnabled(ctx, operator, noPrice.View.OfferingID, true); !errors.Is(err, models.ErrActivationConfiguration) {
		t.Fatalf("unpriced draft accepted publication: %v", err)
	}
	if err := store.SetOperatorOfferingEnabled(ctx, operator, first.View.OfferingID, true); err != nil {
		t.Fatal(err)
	}
	change := CreateOperatorModelInput{ModelID: "declared-text", RequestProtocol: "openai_images", SnapshotID: interfaceSnapshotID,
		ExpectedRevision: &first.View.Revision, ExpectedToken: first.View.ConfigToken, Template: imageTemplate(""), RemovedProtocols: []string{"openai_videos"}}
	if _, err := service.CreateOperatorModel(ctx, store, operator, scope, change); !errors.Is(err, models.ErrCurrentConfigurationConflict) {
		t.Fatalf("published interface re-add bypassed the lock: %v", err)
	}
	if err := store.SetOperatorOfferingEnabled(ctx, operator, first.View.OfferingID, false); err != nil {
		t.Fatal(err)
	}
	ordinary := UpdateOperatorModelInput{ExpectedRevision: first.View.Revision, ExpectedConfigToken: first.View.ConfigToken,
		ExpectedStatus: "unpublished", Template: imageTemplate(first.View.OfferingID)}
	if _, err := service.UpdateOperatorModel(ctx, operator, first.View.OfferingID, ordinary); !errors.Is(err, ErrInvalid) {
		t.Fatalf("ordinary save changed interface without re-add: %v", err)
	}
	readded, err := service.CreateOperatorModel(ctx, store, operator, scope, change)
	if err != nil || readded.View.OfferingID != first.View.OfferingID || readded.View.Status != "unpublished" || readded.View.ModelType != "image" || readded.View.RequestProtocol != "openai_images" ||
		readded.View.ConfigToken == first.View.ConfigToken || string(readded.Configuration.UpstreamReference) != string(first.Configuration.UpstreamReference) {
		t.Fatalf("re-add did not preserve identity and price or reset quote binding: %+v, %v", readded.View, err)
	}
	if _, err := service.CreateOperatorModel(ctx, store, operator, scope, change); !errors.Is(err, models.ErrCurrentConfigurationConflict) {
		t.Fatalf("stale re-add token accepted: %v", err)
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
	if _, err := pool.Exec(ctx, `INSERT INTO model_offerings(id,upstream_snapshot_id,historical_model_key,upstream_model_id,display_name,capability,channel_scope,created_by,updated_by)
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
	for _, key := range []string{legacyID, legacyOffering} {
		history, err := service.Read(ctx, key)
		if err != nil || history.Version != 0 || history.Source != "empty" || history.Template.ModelID != key {
			t.Fatalf("price-only offering template fallback for %q: %+v %v", key, history, err)
		}
	}
	legacyView, err := service.ReadOperatorModel(ctx, legacyID)
	if err != nil || legacyView.Revision != 0 || legacyView.LegacyPriceVersionID != legacyPrice || !legacyView.SupportsMarkupEdit {
		t.Fatalf("legacy draft read adopted or lost price: %+v %v", legacyView, err)
	}
	adopt := UpdateOperatorModelInput{ExpectedStatus: "unpublished", LegacyPriceVersionID: legacyReceipt, Template: imageTemplate(legacyID), MarkupPercent: &markup}
	if _, err = service.UpdateOperatorModel(ctx, operator, legacyID, adopt); !errors.Is(err, ErrConflict) {
		t.Fatalf("accepted mismatched legacy price token: %v", err)
	}
	adopt.LegacyPriceVersionID = legacyPrice
	adopted, err := service.UpdateOperatorModel(ctx, operator, legacyID, adopt)
	if err != nil || adopted.Revision != 1 || adopted.LegacyPriceVersionID != "" || adopted.PricingRule.PerRequest != "1.250000" {
		t.Fatalf("exact legacy draft adoption without catalog = %+v, %v", adopted, err)
	}
	var legacyCallName string
	if err = pool.QueryRow(ctx, `SELECT call_name FROM model_public_call_names WHERE offering_id=$1 AND is_primary`, legacyOffering).Scan(&legacyCallName); err != nil {
		t.Fatal(err)
	}
	if _, err = service.ReadOperatorModel(ctx, legacyCallName); !errors.Is(err, ErrNotFound) {
		t.Fatalf("mutable call name must not be accepted as an operator template key: %v", err)
	}
	if current, err := service.Read(ctx, legacyID); err != nil || current.CurrentConfigurationToken != adopted.ConfigToken || current.Template.ModelID != legacyID {
		t.Fatalf("legacy key did not reach the same current UUID configuration: %+v %v", current, err)
	}
	if _, err = service.UpdateOperatorModel(ctx, operator, legacyID, adopt); !errors.Is(err, ErrConflict) {
		t.Fatalf("already adopted model accepted stale legacy token: %v", err)
	}
}
