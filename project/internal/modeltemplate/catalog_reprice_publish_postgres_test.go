package modeltemplate

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"ai-drama-studio-server/internal/models"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

// This integration test calls the real publisher across independently committed
// transactions; it must never be pointed at an existing application database.
func TestPublishAICostCatalogRepricePostgres(t *testing.T) {
	dir := os.Getenv("CATALOG_REPRICE_TEST_SOCKET_DIR")
	if dir == "" {
		t.Skip("CATALOG_REPRICE_TEST_SOCKET_DIR not configured")
	}
	info, err := os.Stat(dir)
	if err != nil || !filepath.IsAbs(dir) || !strings.HasPrefix(filepath.Base(dir), "catalog-reprice-") || !info.IsDir() || info.Mode().Perm() != 0700 {
		t.Fatal("requires a private disposable PostgreSQL socket directory")
	}
	ctx, cancel := context.WithTimeout(t.Context(), 40*time.Second)
	defer cancel()
	config, err := pgxpool.ParseConfig("postgresql://isolated@localhost:59669/postgres?sslmode=disable")
	if err != nil {
		t.Fatal(err)
	}
	config.ConnConfig.Host, config.ConnConfig.Fallbacks = dir, nil
	pool, err := pgxpool.NewWithConfig(ctx, config)
	if err != nil {
		t.Fatal(err)
	}
	defer pool.Close()
	var fresh bool
	if err := pool.QueryRow(ctx, `SELECT inet_server_addr() IS NULL AND NOT EXISTS(SELECT FROM information_schema.tables WHERE table_schema='public')`).Scan(&fresh); err != nil || !fresh {
		t.Fatalf("requires an empty socket-only test database: %v", err)
	}
	files, err := filepath.Glob("../../migrations/[0-9]*.sql")
	if err != nil || len(files) < 103 {
		t.Fatalf("missing migrations: %v", err)
	}
	for _, path := range files {
		raw, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		name := filepath.Base(path)
		version, err := strconv.Atoi(strings.SplitN(name, "_", 2)[0])
		if err != nil {
			t.Fatal(err)
		}
		if err := pgx.BeginFunc(ctx, pool, func(tx pgx.Tx) error {
			if _, err := tx.Exec(ctx, string(raw), pgx.QueryExecModeSimpleProtocol); err != nil {
				return err
			}
			_, err := tx.Exec(ctx, `INSERT INTO public.schema_migrations(version,name,checksum) VALUES($1,$2,'test-only') ON CONFLICT (version) DO NOTHING`, version, name)
			return err
		}); err != nil {
			t.Fatalf("migration %s: %v", name, err)
		}
	}

	const operator = "95000000-0000-4000-8000-000000000018"
	const bound = "channel:reprice-pinned"
	const comparison = "channel:reprice-compare"
	const modelID = "reprice-fixture"
	if _, err := pool.Exec(ctx, `INSERT INTO public.operators(id,account,account_normalized,password_hash)
		VALUES($1,'reprice_fixture','reprice_fixture','fixture')`, operator); err != nil {
		t.Fatal(err)
	}
	store := models.NewCatalogStore(pool).WithAICostPriceMultiplier("1").WithAICostBillingDefaults("1", 500000, "1").WithAICostVisibility(func(context.Context, string, string) error { return nil })
	service := New(pool).PlatformOnly()
	base := time.Now().Add(-4 * time.Minute).Truncate(time.Microsecond)
	save := func(scope, version, group, cost, unit string, at time.Time) models.CatalogRepriceSnapshot {
		t.Helper()
		payload := fmt.Sprintf(`{"success":true,"data":{"catalog_version":%q,"models":[{"model_name":%q,"model_type":"video","quota_type":1,"video_billing_unit":%q,"enable_groups":[%q],"group_model_prices":{%q:%s},"supported_endpoint_types":["video"]}]}}`, version, modelID, unit, group, group, cost)
		snapshot, err := models.ImportAICostSnapshot([]byte(payload), scope, at)
		if err != nil {
			t.Fatal(err)
		}
		id, err := store.SaveSnapshot(ctx, snapshot)
		if err != nil {
			t.Fatal(err)
		}
		return models.CatalogRepriceSnapshot{Snapshot: snapshot, ReceiptID: id, Complete: true, QuotaPerUnit: 500000}
	}
	first := save(bound, "before", "execution", "3.8", "request", base)
	markup := "10"
	created, err := service.CreateOperatorModel(ctx, store, operator, bound, CreateOperatorModelInput{
		ModelID: modelID, RequestProtocol: "openai_videos", SnapshotID: first.ReceiptID, MarkupPercent: &markup,
		Template: Template{SchemaVersion: 1, Capabilities: []Capability{{ID: "video_generation", Label: "视频", Adapter: "aicost_video", Parameters: []Field{{Name: "prompt", Type: "text", Label: "提示词"}}}}},
	})
	if err != nil {
		t.Fatalf("create fixture: %v", err)
	}
	id := created.View.OfferingID
	if err := store.SetOperatorOfferingEnabled(ctx, operator, id, true); err != nil {
		t.Fatalf("publish fixture: %v", err)
	}
	activation := func() models.Activation {
		t.Helper()
		a, err := models.ReadActivationByOffering(ctx, pool, id, time.Now())
		if err != nil || !a.CurrentConfiguration {
			t.Fatalf("read active runtime contract: %+v, %v", a, err)
		}
		return a
	}
	before := activation()
	if before.Price.Rule.PerRequest != "4.180000" {
		t.Fatalf("wrong original price: %+v", before.Price.Rule)
	}
	primary := save(bound, "round-two-primary", "execution", "3.6", "request", base.Add(time.Second))
	secondary := save(comparison, "round-two-secondary", "discount", "2.9", "request", base.Add(time.Second))
	scopes := []string{comparison, bound}
	round := []models.CatalogRepriceSnapshot{primary, secondary}
	publish := func(round []models.CatalogRepriceSnapshot) *models.CatalogRepriceApplied {
		t.Helper()
		p, err := store.PublishAICostCatalogReprice(ctx, operator, id, scopes, round)
		if err != nil {
			t.Fatal(err)
		}
		return p
	}
	assertHeld := func(evidence []models.CatalogRepriceSnapshot, expectedVersion string) {
		t.Helper()
		if p := publish(evidence); p != nil {
			t.Fatalf("invalid evidence or replay mutated the price: %+v", p)
		}
		if a := activation(); a.Price.ID != expectedVersion {
			t.Fatalf("unexpected price version after no-op: %s", a.Price.ID)
		}
	}
	assertHeld([]models.CatalogRepriceSnapshot{primary}, before.Price.ID)
	untrusted := secondary
	untrusted.Complete = false
	assertHeld([]models.CatalogRepriceSnapshot{primary, untrusted}, before.Price.ID)
	assertHeld([]models.CatalogRepriceSnapshot{first, secondary}, before.Price.ID)

	observedRound := append([]models.CatalogRepriceSnapshot(nil), round...)
	for i := range observedRound {
		observedRound[i].Complete = false
	}
	ids, err := store.ObservedAICostRepriceOfferings(ctx, scopes)
	if err != nil || len(ids) != 1 || ids[0] != id {
		t.Fatalf("observed offerings: %v %v", ids, err)
	}
	applied, err := store.PublishObservedAICostCatalogReprice(ctx, operator, id, observedRound)
	if err != nil {
		t.Fatal(err)
	}
	if applied == nil || applied.PreviousPriceVersionID != before.Price.ID || applied.PriceVersionID == before.Price.ID || applied.Reference.Scope != comparison || applied.Reference.Group != "discount" {
		t.Fatalf("missing or incorrect applied result: %+v", applied)
	}
	after := activation()
	if after.Price.ID != applied.PriceVersionID || after.Price.Rule.PerRequest != "3.190000" || after.PriceSource.CatalogPriceBasis == nil || after.PriceSource.CatalogPriceBasis.ReceiptID != secondary.ReceiptID {
		t.Fatalf("current version lacks the selected price basis: %+v", after)
	}
	if after.CredentialScope != before.CredentialScope || after.UpstreamModel != before.UpstreamModel || after.Endpoint != before.Endpoint || string(after.Catalog) != string(before.Catalog) || after.PriceSource.SnapshotID != first.ReceiptID ||
		after.PriceSource.Group != before.PriceSource.Group || after.PriceSource.AICostBilling.Group != before.PriceSource.AICostBilling.Group || after.PriceSource.BillingMode != before.PriceSource.BillingMode {
		t.Fatalf("repricing altered actual routing or original billing-source binding: %+v", after)
	}
	assertHeld(round, applied.PriceVersionID)
	var originalRate, originalGroup string
	var retired bool
	if err := pool.QueryRow(ctx, `SELECT pricing_rule->>'per_request',upstream_reference->>'group',retired_at IS NOT NULL FROM public.price_versions WHERE id=$1`, before.Price.ID).Scan(&originalRate, &originalGroup, &retired); err != nil || originalRate != "4.180000" || originalGroup != "execution" || !retired {
		t.Fatalf("historical price unavailable or changed: %s %s retired=%v %v", originalRate, originalGroup, retired, err)
	}
	var audits, versions int
	if err := pool.QueryRow(ctx, `SELECT (SELECT count(*) FROM public.aicost_catalog_price_changes WHERE offering_id=$1 AND previous_price_version_id=$2 AND price_version_id=$3),
		(SELECT count(*) FROM public.price_versions WHERE offering_id=$1)`, id, before.Price.ID, after.Price.ID).Scan(&audits, &versions); err != nil || audits != 1 || versions != 2 {
		t.Fatalf("price and audit writes not singular: audits=%d versions=%d %v", audits, versions, err)
	}

	edit, err := service.Read(ctx, id)
	if err != nil {
		t.Fatal(err)
	}
	markup = "20"
	updated, err := service.UpdateOperatorModel(ctx, operator, id, UpdateOperatorModelInput{
		ExpectedRevision: edit.Version, ExpectedConfigToken: edit.CurrentConfigurationToken, ExpectedStatus: "published", Template: edit.Template, MarkupPercent: &markup,
	})
	if err != nil || updated.PricingRule == nil || updated.PricingRule.PerRequest != "3.480000" {
		t.Fatalf("markup edited from old execution rate instead of detached basis: %+v, %v", updated, err)
	}
	afterMarkup := activation()
	if afterMarkup.PriceSource.Group != "execution" || afterMarkup.CredentialScope != bound || afterMarkup.PriceSource.CatalogPriceBasis == nil || afterMarkup.PriceSource.CatalogPriceBasis.ReceiptID != secondary.ReceiptID {
		t.Fatalf("markup discarded pricing provenance or affected execution: %+v", afterMarkup)
	}
	assertHeld(round, afterMarkup.Price.ID)

	// Force the last write to fail after the next price is ready. Neither
	// the new current pointer nor its immutable version may survive.
	nextPrimary := save(bound, "round-three-primary", "execution", "3.6", "request", base.Add(2*time.Second))
	nextSecondary := save(comparison, "round-three-secondary", "discount", "2.7", "request", base.Add(2*time.Second))
	nextRound := []models.CatalogRepriceSnapshot{nextPrimary, nextSecondary}
	if _, err := pool.Exec(ctx, `CREATE FUNCTION reject_fixture_reprice_audit() RETURNS trigger LANGUAGE plpgsql AS $$
		BEGIN RAISE EXCEPTION 'fixture: audit write rejected'; END $$;
		CREATE TRIGGER reject_fixture_reprice_audit BEFORE INSERT ON public.aicost_catalog_price_changes
		FOR EACH ROW EXECUTE FUNCTION reject_fixture_reprice_audit()`); err != nil {
		t.Fatal(err)
	}
	if p, err := store.PublishAICostCatalogReprice(ctx, operator, id, scopes, nextRound); p != nil || err == nil || !strings.Contains(err.Error(), "fixture: audit write rejected") {
		t.Fatalf("expected audit rejection to abort candidate: %+v %v", p, err)
	}
	if _, err := pool.Exec(ctx, `DROP TRIGGER reject_fixture_reprice_audit ON public.aicost_catalog_price_changes`); err != nil {
		t.Fatal(err)
	}
	if a := activation(); a.Price.ID != afterMarkup.Price.ID || a.Price.Rule.PerRequest != "3.480000" {
		t.Fatalf("price survived an aborted audit transaction: %+v", a.Price)
	}
	if err := pool.QueryRow(ctx, `SELECT count(*) FROM public.price_versions WHERE offering_id=$1`, id).Scan(&versions); err != nil || versions != 3 {
		t.Fatalf("aborted audit left a price version: %d %v", versions, err)
	}

	// A later failure supersedes the still-retained (and otherwise lower)
	// comparison price: it cannot be replayed as the latest round.
	if err := store.RecordCatalogSyncFailure(ctx, comparison, base.Add(3*time.Second)); err != nil {
		t.Fatal(err)
	}
	assertHeld(nextRound, afterMarkup.Price.ID)
	secondsPrimary := save(bound, "round-four-primary", "execution", "0.3", "second", base.Add(4*time.Second))
	secondsSecondary := save(comparison, "round-four-secondary", "discount", "0.2", "second", base.Add(4*time.Second))
	assertHeld([]models.CatalogRepriceSnapshot{secondsPrimary, secondsSecondary}, afterMarkup.Price.ID)

	// Both are the latest accepted receipts and agree with the currently active
	// unit, but they were not collected in the same refresh window.
	earlier := save(bound, "mixed-age-primary", "execution", "3.6", "request", base.Add(5*time.Second))
	newer := save(comparison, "mixed-age-secondary", "discount", "2.6", "request", base.Add(3*time.Minute))
	assertHeld([]models.CatalogRepriceSnapshot{earlier, newer}, afterMarkup.Price.ID)
	if err := pool.QueryRow(ctx, `SELECT count(*) FROM public.aicost_catalog_price_changes WHERE offering_id=$1`, id).Scan(&versions); err != nil || versions != 1 {
		t.Fatalf("rejected quote pair emitted a price change: %d %v", versions, err)
	}

	// Exercise the actual observed writer for an increase and then a clean
	// withdrawal. The latter is advisory until quote-free admission is wired.
	rise := save(bound, "observed-rise", "execution", "3.8", "request", base.Add(3*time.Minute+time.Second))
	rise.Complete = false
	raised, err := store.PublishObservedAICostCatalogReprice(ctx, operator, id, []models.CatalogRepriceSnapshot{rise})
	if err != nil || raised == nil || raised.PreviousPriceVersionID != afterMarkup.Price.ID {
		t.Fatalf("observed increase was not persisted: %+v %v", raised, err)
	}
	if a := activation(); a.Price.Rule.PerRequest != "4.560000" || a.PriceSource.Group != before.PriceSource.Group || a.PriceSource.SnapshotID != before.PriceSource.SnapshotID {
		t.Fatalf("observed increase changed execution or lost markup: %+v", a)
	}
	withdrawnAt := base.Add(3*time.Minute + 2*time.Second)
	withdrawn, err := models.ImportAICostSnapshot([]byte(fmt.Sprintf(`{"success":true,"data":{"catalog_version":"observed-no-tariff","models":[{"model_name":%q,"model_type":"video","quota_type":1,"video_billing_unit":"request","enable_groups":["execution"],"model_price":null}]}}`, modelID)), bound, withdrawnAt)
	if err != nil {
		t.Fatal(err)
	}
	receipt, err := store.SaveSnapshot(ctx, withdrawn)
	if err != nil {
		t.Fatal(err)
	}
	if p, err := store.PublishObservedAICostCatalogReprice(ctx, operator, id, []models.CatalogRepriceSnapshot{{Snapshot: withdrawn, ReceiptID: receipt}}); err != nil || p != nil || activation().Price.ID != raised.PriceVersionID {
		t.Fatalf("unwired withdrawal must not mutate the active price: %+v %v", p, err)
	}
	if p, err := store.PublishObservedAICostCatalogPricing(ctx, operator, id, []models.CatalogRepriceSnapshot{{Snapshot: withdrawn, ReceiptID: receipt}}, true); err != nil || p != nil || activation().Price.ID != raised.PriceVersionID {
		t.Fatalf("untested media admission must not enter actual-only even when enabled: %+v %v", p, err)
	}

	const textID = "reprice-fixture-text"
	saveText := func(version, tariff string, at time.Time) models.CatalogRepriceSnapshot {
		t.Helper()
		payload := fmt.Sprintf(`{"success":true,"data":{"catalog_version":%q,"models":[{"model_name":%q,"model_type":"language","quota_type":1,"enable_groups":["execution"],"group_ratios":{"execution":1},"model_price":%s,"supported_endpoint_types":["openai"]},{"model_name":%q,"model_type":"video","quota_type":1,"video_billing_unit":"request","enable_groups":["execution"],"model_price":3.8}]}}`, version, textID, tariff, modelID)
		snapshot, err := models.ImportAICostSnapshot([]byte(payload), bound, at)
		if err != nil {
			t.Fatal(err)
		}
		receipt, err := store.SaveSnapshot(ctx, snapshot)
		if err != nil {
			t.Fatal(err)
		}
		return models.CatalogRepriceSnapshot{Snapshot: snapshot, ReceiptID: receipt}
	}
	textFirst := saveText("text-priced", "3.8", withdrawnAt.Add(time.Second))
	text, err := service.CreateOperatorModel(ctx, store, operator, bound, CreateOperatorModelInput{
		ModelID: textID, RequestProtocol: "openai_chat", SnapshotID: textFirst.ReceiptID, MarkupPercent: &markup,
		Template: Template{SchemaVersion: 1, Capabilities: []Capability{{ID: "text_chat", Label: "文字", Adapter: "openai_chat", Parameters: []Field{{Name: "prompt", Type: "text", Label: "提示词"}}}}},
	})
	if err != nil {
		t.Fatalf("text fixture: %v", err)
	}
	textOffering := text.View.OfferingID
	if err := store.SetOperatorOfferingEnabled(ctx, operator, textOffering, true); err != nil {
		t.Fatal(err)
	}
	readText := func() models.Activation {
		t.Helper()
		a, err := models.ReadActivationByOffering(ctx, pool, textOffering, time.Now())
		if err != nil {
			t.Fatal(err)
		}
		return a
	}
	textBefore := readText()
	textWithdrawn := saveText("text-withdrawn", "null", withdrawnAt.Add(2*time.Second))
	textRound := []models.CatalogRepriceSnapshot{textWithdrawn}
	if p, err := store.PublishObservedAICostCatalogReprice(ctx, operator, textOffering, textRound); err != nil || p != nil || readText().Price.ID != textBefore.Price.ID {
		t.Fatalf("default policy accepted withdrawal: %+v %v", p, err)
	}
	if p, err := store.PublishObservedAICostCatalogPricing(ctx, operator, textOffering, textRound, true); err != nil || p == nil {
		t.Fatalf("withdrawing test text tariff: %+v %v", p, err)
	}
	textAfter := readText()
	if !textAfter.PriceSource.UsesActualCatalogBilling() || textAfter.Price.Rule != textBefore.Price.Rule || textAfter.MaxPoints != "0.000000" || textAfter.CredentialScope != textBefore.CredentialScope || textAfter.PriceSource.Group != textBefore.PriceSource.Group {
		t.Fatalf("actual-only changed frozen terms or left a stale maximum: %+v", textAfter)
	}
	restored := saveText("text-restored", "3.8", withdrawnAt.Add(3*time.Second))
	if p, err := store.PublishObservedAICostCatalogReprice(ctx, operator, textOffering, []models.CatalogRepriceSnapshot{restored}); err != nil || p == nil || readText().PriceSource.UsesActualCatalogBilling() {
		t.Fatalf("restoring same amount was not published: %+v %v", p, err)
	}
	quoteOnlyAt := withdrawnAt.Add(4 * time.Second)
	partialPayload := fmt.Sprintf(`{"success":true,"data":{"catalog_version":"changed-membership","models":[{"model_name":%q,"model_type":"video","quota_type":1,"video_billing_unit":"request","enable_groups":["execution"],"group_model_prices":{"execution":2.9}}]}}`, modelID)
	partial, err := models.ImportAICostSnapshot([]byte(partialPayload), bound, quoteOnlyAt)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := store.SaveSnapshot(ctx, partial); !errors.Is(err, models.ErrCatalogCoverageUnverified) {
		t.Fatalf("discovery unexpectedly accepted membership loss: %v", err)
	}
	quoteReceipt, err := store.SaveCoverageQuoteReceipt(ctx, partial)
	if err != nil {
		t.Fatal(err)
	}
	if p, err := store.PublishObservedAICostCatalogPricing(ctx, operator, id, []models.CatalogRepriceSnapshot{{Snapshot: partial, ReceiptID: quoteReceipt, QuoteOnly: true}}, true); err != nil || p == nil || activation().Price.Rule.PerRequest != "3.480000" {
		t.Fatalf("fresh positive quote could not update independent price: %+v %v", p, err)
	}
	var latest string
	if err := pool.QueryRow(ctx, `SELECT id::text FROM public.upstream_catalog_snapshots WHERE source_scope=$1 AND fetch_status='succeeded' ORDER BY fetched_at DESC LIMIT 1`, bound).Scan(&latest); err != nil || latest != restored.ReceiptID {
		t.Fatalf("quote-only receipt became discoverable: %v, %v", latest, err)
	}
	partialCurrent := activation().Price.ID
	if err := store.RecordCatalogSyncFailure(ctx, bound, quoteOnlyAt.Add(time.Second)); err != nil {
		t.Fatal(err)
	}
	if _, err := store.SaveCoverageQuoteReceipt(ctx, partial); !errors.Is(err, models.ErrCatalogSnapshotStale) {
		t.Fatalf("superseded observation could mint new quote evidence: %v", err)
	}
	if p, err := store.PublishObservedAICostCatalogPricing(ctx, operator, id, []models.CatalogRepriceSnapshot{{Snapshot: partial, ReceiptID: quoteReceipt, QuoteOnly: true}}, true); err != nil || p != nil || activation().Price.ID != partialCurrent {
		t.Fatalf("superseded quote-only receipt could publish: %+v %v", p, err)
	}
}
