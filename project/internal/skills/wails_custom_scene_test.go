package skills

import (
	"context"
	"strings"
	"testing"

	"github.com/jackc/pgx/v5"
)

const customSceneUUID = "00000000-0000-4000-8000-000000000001"

type customSceneDB struct{ sourceGraphDB }

func (db *customSceneDB) QueryRow(_ context.Context, query string, args ...any) pgx.Row {
	if strings.Contains(query, "SELECT kind,stages") && args[0] == customSceneUUID {
		return fakeManualRow{values: []any{"story", []string{"script"}}}
	}
	return fakeManualRow{err: pgx.ErrNoRows}
}

func (db *customSceneDB) Query(ctx context.Context, query string, args ...any) (pgx.Rows, error) {
	if strings.Contains(query, "SELECT id::text,kind,label,suggestion") {
		return &fakeManualRows{values: [][]any{{customSceneUUID, "story", "自定义题材", "", false, []string{"script"}}}}, nil
	}
	rows, err := db.sourceGraphDB.Query(ctx, query, args...)
	if err == nil && strings.Contains(query, "UNION ALL SELECT 'uploaded/'") {
		r := rows.(*fakeManualRows)
		r.values = append(r.values, []any{uploadedSkillKey(customSceneUUID), "custom narrative reference", "uploaded", int64(1)})
	}
	return rows, err
}

func TestWailsRemoteCustomStoryCatalogAndAssembly(t *testing.T) {
	db := &customSceneDB{sourceGraphDB{manuals: map[string]string{
		projectContract: "contract", "core/15_prose_policy": "prose",
		"core/12_source_modes": "sources", "core/30_screenwriter": "writer",
		"library/directing/rhythm-curve.md": "rhythm", "library/directing/satisfaction-matrix.md": "satisfaction",
		"core/actor_performance.md": "performance",
	}}}
	store := ManualStore{DB: db}
	options, err := store.WailsRemoteOptions(t.Context(), "script", "", "novel", "")
	if err != nil || len(options) != 1 || options[0].ID != "custom."+customSceneUUID {
		t.Fatalf("custom catalog: %+v %v", options, err)
	}
	var trace SkillTrace
	trace.EnableContextManifest()
	out, err := store.AssembleTextSystem(t.Context(), StageRequest{
		Profile: WailsRemoteProfile, Stage: "script", SourceMode: "novel",
		OptionIDs: []string{"custom." + customSceneUUID}, Trace: &trace,
	})
	if err != nil || !strings.Contains(out, "custom narrative reference") || len(trace.ManifestHeaders()) == 0 {
		t.Fatalf("custom assembly: %v", err)
	}
	if _, err := store.AssembleTextSystem(t.Context(), StageRequest{
		Profile: WailsRemoteProfile, Stage: "outline", SourceMode: "novel",
		OptionIDs: []string{"custom." + customSceneUUID},
	}); err == nil {
		t.Fatal("custom option accepted outside its configured stage")
	}
}
