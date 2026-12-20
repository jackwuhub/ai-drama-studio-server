package modeltemplate

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"ai-drama-studio-server/internal/models"
	"github.com/jackc/pgx/v5"
)

const defaultCatalog = `{"success":true,"data":{"catalog_version":"current","supported_endpoint":{
	"openai":{"method":"POST","path":"/v1/chat/completions"}},"models":[
	{"model_name":"catalog-model","model_type":"language","supported_endpoint_types":["openai"]},
	{"model_name":"review-only","model_type":"video","supported_endpoint_types":["openai"]}]}}`

type draftResultRow struct {
	snapshot, catalog, fallback, saved string
	version                            int64
	updatedAt                          *time.Time
}

type platformConfigTestRow struct {
	version int64
	updated *time.Time
}

type missingPlatformRow struct{}

func (missingPlatformRow) Scan(...any) error { return pgx.ErrNoRows }

func TestPlatformOnlyConfiguredProbeRejectsUnboundSavedTemplateWithoutCatalog(t *testing.T) {
	reads := 0
	db := modelTypeQuery(func(_ context.Context, query string, _ ...any) pgx.Row {
		reads++
		if strings.Contains(query, "upstream_catalog_snapshots") {
			t.Fatalf("unexpected import access: %s", query)
		}
		if reads == 1 {
			return savedUnboundRow{}
		}
		return missingPlatformRow{}
	})
	if _, err := ReadSavedPlatformConfiguration(t.Context(), db, "unbound"); !errors.Is(err, ErrNotFound) || reads != 2 {
		t.Fatalf("reads=%d err=%v", reads, err)
	}
}

type savedUnboundRow struct{}

func (savedUnboundRow) Scan(dst ...any) error {
	*dst[0].(*int64) = 1
	*dst[1].(*[]byte) = []byte(`{"schema_version":1,"model_id":"unbound","capabilities":[]}`)
	return nil
}

func (r platformConfigTestRow) Scan(dest ...any) error {
	*dest[0].(*string) = "text"
	*dest[1].(*int64) = r.version
	if r.version > 0 {
		*dest[2].(*[]byte) = []byte(`{"schema_version":1,"model_id":"mdl-platform","capabilities":[]}`)
		*dest[3].(**time.Time) = r.updated
	}
	return nil
}

func TestPlatformConfigurationNeverQueriesImportCatalog(t *testing.T) {
	now := time.Now()
	for _, row := range []platformConfigTestRow{{}, {version: 2, updated: &now}} {
		db := modelTypeQuery(func(_ context.Context, query string, args ...any) pgx.Row {
			if query != platformConfigurationSQL || strings.Contains(query, "upstream_catalog_snapshots") || len(args) != 1 || args[0] != "mdl-platform" {
				t.Fatalf("unexpected platform configuration query: %s %v", query, args)
			}
			return row
		})
		d, err := readPlatformConfiguration(t.Context(), db, "mdl-platform")
		if err != nil || d.ModelType != "text" || d.Version != row.version || d.CatalogDefault != nil || d.Template.ModelID != "mdl-platform" || (d.Source == "saved") != (row.version > 0) {
			t.Fatalf("configuration: %+v %v", d, err)
		}
		if kind, err := modelTypeForConfiguration(t.Context(), db, "mdl-platform"); kind != "text" || err != nil {
			t.Fatalf("save classification: %s %v", kind, err)
		}
	}
}

func (r draftResultRow) Scan(dest ...any) error {
	*dest[0].(*string) = r.snapshot
	*dest[1].(*[]byte) = []byte(r.catalog)
	*dest[2].(*string) = r.fallback
	*dest[3].(*int64) = r.version
	*dest[4].(*[]byte) = []byte(r.saved)
	*dest[5].(**time.Time) = r.updatedAt
	return nil
}

func TestReadDraftCatalogDefaultAndSavedOverride(t *testing.T) {
	const model = "catalog-model"
	base := draftResultRow{snapshot: "latest-primary", catalog: defaultCatalog}
	now := time.Now()
	read := func(model string, row draftResultRow) Draft {
		t.Helper()
		db := modelTypeQuery(func(_ context.Context, sql string, args ...any) pgx.Row {
			if !strings.Contains(sql, "fetch_status='succeeded' AND source_scope=$2") ||
				!strings.Contains(sql, "ORDER BY fetched_at DESC,id DESC LIMIT 1") ||
				!strings.Contains(sql, "WHERE model_id=$1 ORDER BY version DESC LIMIT 1") ||
				!strings.Contains(sql, "catalog_version IS DISTINCT FROM $3") || len(args) != 3 || args[0] != model || args[1] != models.AICostPrimaryScope || args[2] != models.ManualCatalogVersion {
				t.Fatalf("expected latest successful primary snapshot and explicit draft only: %s %v", sql, args)
			}
			return row
		})
		d, err := readDraft(t.Context(), db, model)
		if err != nil {
			t.Fatal(err)
		}
		return d
	}
	d := read(model, base)
	if d.Version != 0 || d.Source != "catalog" || d.ModelType != "text" || len(d.Template.Capabilities) != 1 ||
		d.Template.Capabilities[0].ID != "text_chat" || d.CatalogDefault == nil || d.CatalogDefault.SnapshotID != "latest-primary" ||
		d.CatalogDefault.CatalogVersion != "current" || d.CatalogDefault.ParserVersion != models.RequestAssociationVersion || !d.UpdatedAt.IsZero() {
		t.Fatalf("not a read-time catalog default: %+v", d)
	}
	base.saved, base.version, base.updatedAt = `{"schema_version":1,"model_id":"catalog-model","capabilities":[]}`, 4, &now
	d = read(model, base)
	if d.Version != 4 || d.Source != "saved" || len(d.Template.Capabilities) != 0 || d.CatalogDefault == nil ||
		len(d.CatalogDefault.Capabilities) != 1 || !d.UpdatedAt.Equal(now) {
		t.Fatalf("saved-empty override or separate restorable baseline lost: %+v", d)
	}
	refreshed := base
	refreshed.snapshot = "refreshed-primary"
	refreshed.catalog = strings.NewReplacer(`"current"`, `"refresh"`, `"openai"`, `"anthropic"`, `"/v1/chat/completions"`, `"/v1/messages"`).Replace(base.catalog)
	d = read(model, refreshed)
	if d.Version != 4 || d.Source != "saved" || len(d.Template.Capabilities) != 0 || d.CatalogDefault == nil ||
		d.CatalogDefault.SnapshotID != "refreshed-primary" || d.CatalogDefault.Capabilities[0].ID != "text_claude" {
		t.Fatalf("new snapshot must refresh only the independent default: %+v", d)
	}
	refreshed.saved, refreshed.version, refreshed.updatedAt = "", 0, nil
	d = read(model, refreshed)
	if d.Version != 0 || d.Source != "catalog" || d.Template.Capabilities[0].ID != "text_claude" {
		t.Fatalf("new snapshot should replace an unsaved effective template: %+v", d)
	}
	base.saved, base.version, base.updatedAt, base.fallback = "", 0, nil, "video"
	d = read("review-only", base)
	if d.Source != "empty" || d.ModelType != "video" || d.CatalogDefault == nil || len(d.CatalogDefault.Capabilities) != 0 || len(d.CatalogDefault.Issues) == 0 {
		t.Fatalf("review-only model should retain evidence without a populated template: %+v", d)
	}
	d = read("absent", base)
	if d.Source != "empty" || d.ModelType != "video" || d.CatalogDefault != nil || len(d.Template.Capabilities) != 0 {
		t.Fatalf("absent model should use only offering classification, not guessed capabilities: %+v", d)
	}
	d = read("absent", draftResultRow{})
	if d.Source != "empty" || d.ModelType != "other" || d.Version != 0 || d.CatalogDefault != nil {
		t.Fatalf("missing primary snapshot must not seed a draft: %+v", d)
	}
}

func TestReadDraftRejectsCorruptPrimaryCatalog(t *testing.T) {
	db := modelTypeQuery(func(context.Context, string, ...any) pgx.Row {
		return draftResultRow{snapshot: "latest", catalog: `{"success":false}`, fallback: "text"}
	})
	if _, err := readDraft(t.Context(), db, "catalog-model"); !errors.Is(err, ErrStorage) {
		t.Fatalf("invalid current catalog must fail closed: %v", err)
	}
}
