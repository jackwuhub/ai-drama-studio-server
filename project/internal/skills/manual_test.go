package skills

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"testing/fstest"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
)

func TestManualPathAndSize(t *testing.T) {
	for _, key := range []string{"core/00_project_contract", "core/40_storyboard_director", "library/combat", "library/combat/combat-core", "library/story/wuxia/narrative", "library/cinema/ozu-low-angle/camera.md", "library/cinema/_nature", "vprompt/performance", "stage/storyboard", "stage/video_prompt"} {
		if !ValidManualPath(key) {
			t.Errorf("valid key rejected: %s", key)
		}
	}
	for _, key := range []string{"../secrets", "/etc/passwd", "core/../../secret", "stage/unknown", "stage/storyboard/../../secret", "library/other/name", "library/cinema/x/../../secret", "core/00_project_contract.md.md", "core/00_project_contract.md/x", "library/combat\\../../passwd"} {
		if ValidManualPath(key) {
			t.Errorf("invalid key accepted: %s", key)
		}
	}
	if !errors.Is(validateManual(projectContract, strings.Repeat("a", maxManualBytes+1)), ErrInvalidManual) {
		t.Fatal("oversized manual accepted")
	}
	if !errors.Is(validateManual(projectContract, "  \n"), ErrInvalidManual) {
		t.Fatal("blank manual accepted")
	}
}

func TestManualAssembleContractOrderOverrideStage(t *testing.T) {
	manuals := map[string]Manual{
		projectContract:               {Body: "contract", Source: "builtin"},
		"core/40_storyboard_director": {Body: "custom director", Source: "override"},
		"core/47_camera_essentials":   {Body: "camera", Source: "builtin"},
		"library/combat":              {Body: "custom combat", Source: "override"},
		"library/combat/combat-core":  {Body: "builtin combat", Source: "builtin"},
		"stage/storyboard":            {Body: "stage addition", Source: "override"},
	}
	out, err := assembleManuals("storyboard", []string{"core/40_storyboard_director", "core/47_camera_essentials", "library/combat/combat-core"}, manuals)
	if err != nil {
		t.Fatal(err)
	}
	parts := []string{"contract", "custom director", "camera", "custom combat", "stage addition"}
	last := -1
	for _, part := range parts {
		i := strings.Index(out, part)
		if i <= last {
			t.Fatalf("wrong manual order: %s", out)
		}
		last = i
	}
	if !strings.Contains(out, "core/40_storyboard_director（用户自定义 skill）") {
		t.Fatal("override not marked")
	}
	if strings.Contains(out, "builtin director") || strings.Contains(out, "builtin combat") {
		t.Fatal("original body leaked alongside override")
	}
	delete(manuals, "library/combat")
	manuals["core/40_storyboard_director"] = Manual{Body: "builtin director", Source: "builtin"}
	out, err = assembleManuals("storyboard", []string{"core/40_storyboard_director", "core/47_camera_essentials", "library/combat/combat-core"}, manuals)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out, "builtin director") || !strings.Contains(out, "builtin combat") || strings.Contains(out, "custom director") || strings.Contains(out, "custom combat") {
		t.Fatal("failed to restore builtin on override removal")
	}
	if !strings.Contains(out, "builtin combat\n\n") && !strings.Contains(out, "camera\n\n") {
		t.Fatal("manual sections lack separators")
	}
	if !strings.HasSuffix(out, "\n\nstage addition") {
		t.Fatal("stage addition must be separated from manuals")
	}
}

func TestManualDuplicateKeysAndSize(t *testing.T) {
	for _, keys := range [][]string{{projectContract, "core/40_storyboard_director"}, {"core/40_storyboard_director", "core/40_storyboard_director.md"}, {"stage/storyboard"}, {"library/combat"}, {"../secret"}} {
		store := ManualStore{}
		if _, err := store.AssembleStage(context.Background(), "storyboard", keys...); !errors.Is(err, ErrInvalidManual) {
			t.Fatalf("accepted duplicate or invalid keys %v: %v", keys, err)
		}
	}
	if err := validateKeys([]string{"core/40_storyboard_director", "core/40_storyboard_director.md"}); !errors.Is(err, ErrInvalidManual) {
		t.Fatalf("duplicate alias not rejected: %v", err)
	}
	manuals := map[string]Manual{projectContract: {Body: strings.Repeat("a", maxAssembledBytes)}}
	if _, err := assembleManuals("video_prompt", nil, manuals); !errors.Is(err, ErrInvalidManual) {
		t.Fatalf("oversized assembly not rejected: %v", err)
	}
}

type fakeManualRow struct {
	values []any
	err    error
}

func (r fakeManualRow) Scan(dest ...any) error {
	if r.err != nil {
		return r.err
	}
	for i, v := range r.values {
		switch d := dest[i].(type) {
		case *int64:
			*d = v.(int64)
		case *string:
			*d = v.(string)
		case *bool:
			*d = v.(bool)
		case *[]string:
			*d = v.([]string)
		}
	}
	return nil
}

type fakeManualRows struct {
	values [][]any
	index  int
}

func (r *fakeManualRows) Close()                                       {}
func (r *fakeManualRows) Err() error                                   { return nil }
func (r *fakeManualRows) CommandTag() pgconn.CommandTag                { return pgconn.CommandTag{} }
func (r *fakeManualRows) FieldDescriptions() []pgconn.FieldDescription { return nil }
func (r *fakeManualRows) Next() bool {
	if r.index == len(r.values) {
		return false
	}
	r.index++
	return true
}
func (r *fakeManualRows) Scan(dest ...any) error {
	return fakeManualRow{values: r.values[r.index-1]}.Scan(dest...)
}
func (r *fakeManualRows) Values() ([]any, error) { return r.values[r.index-1], nil }
func (r *fakeManualRows) RawValues() [][]byte    { return nil }
func (r *fakeManualRows) Conn() *pgx.Conn        { return nil }

type fakeManualDB struct {
	queries        []string
	args           [][]any
	rows           []fakeManualRow
	resultRows     [][]any
	uploadRows     [][]any
	metadataRows   [][]any
	metadataStages map[string][]string
	tag            pgconn.CommandTag
}

func (db *fakeManualDB) QueryRow(_ context.Context, sql string, args ...any) pgx.Row {
	if strings.Contains(sql, "SELECT stages FROM public.workbench_builtin_skill_metadata") {
		if stages, ok := db.metadataStages[args[0].(string)]; ok {
			return fakeManualRow{values: []any{stages}}
		}
		return fakeManualRow{err: pgx.ErrNoRows}
	}
	db.queries = append(db.queries, sql)
	db.args = append(db.args, args)
	row := db.rows[0]
	db.rows = db.rows[1:]
	return row
}
func (db *fakeManualDB) Query(_ context.Context, sql string, args ...any) (pgx.Rows, error) {
	if strings.Contains(sql, "SELECT option_id,label,suggestion,stages") {
		return &fakeManualRows{values: db.metadataRows}, nil
	}
	db.queries = append(db.queries, sql)
	db.args = append(db.args, args)
	if strings.Contains(sql, "SELECT id::text,kind,label,suggestion,preview IS NOT NULL") {
		return &fakeManualRows{values: db.uploadRows}, nil
	}
	return &fakeManualRows{values: db.resultRows}, nil
}
func (db *fakeManualDB) Exec(_ context.Context, sql string, args ...any) (pgconn.CommandTag, error) {
	db.queries = append(db.queries, sql)
	db.args = append(db.args, args)
	return db.tag, nil
}

func TestManualSQLConflictAndCanonicalPath(t *testing.T) {
	ctx := context.Background()
	key := "core/40_storyboard_director"
	operator := "00000000-0000-4000-8000-000000000001"
	db := &fakeManualDB{rows: []fakeManualRow{{err: pgx.ErrNoRows}, {values: []any{int64(4)}}, {err: pgx.ErrNoRows}, {err: pgx.ErrNoRows}}}
	store := ManualStore{DB: db}
	rev, err := store.PutBuiltin(ctx, key+".md", "built-in")
	if err != nil || rev != 4 || !strings.Contains(db.queries[0], "ON CONFLICT (path, source)") || db.args[0][0] != key || !strings.Contains(db.queries[1], "source = 'builtin'") {
		t.Fatalf("builtin no-op path/revision: %d %v %v", rev, err, db.queries)
	}
	if _, err := store.PutOverride(ctx, key+".md", "custom", 0, operator); !errors.Is(err, ErrRevisionConflict) || !strings.Contains(db.queries[2], "ON CONFLICT DO NOTHING") || db.args[2][0] != key || db.args[2][3] != operator {
		t.Fatalf("create conflict not detected: %v %v", err, db.queries)
	}
	if _, err := store.PutOverride(ctx, key, "custom", 3, operator); !errors.Is(err, ErrRevisionConflict) || !strings.Contains(db.queries[3], "revision = $3") || db.args[3][2] != int64(3) {
		t.Fatalf("update conflict not detected: %v %v", err, db.queries)
	}
	if err := store.DeleteOverride(ctx, key, 3, operator); !errors.Is(err, ErrRevisionConflict) || !strings.Contains(db.queries[4], "source = 'override'") {
		t.Fatalf("delete conflict not detected: %v %v", err, db.queries)
	}
}

func TestManualGetListAndStageQuery(t *testing.T) {
	ctx := context.Background()
	key := "core/40_storyboard_director"
	db := &fakeManualDB{resultRows: [][]any{{key, "custom", "override", int64(3)}}}
	store := ManualStore{DB: db}
	got, err := store.Get(ctx, key+".md")
	if err != nil || got[key+".md"].Body != "custom" || got[key+".md"].Revision != 3 || got[key+".md"].Source != "override" {
		t.Fatalf("batch resolution: %v %v", got, err)
	}
	if !strings.Contains(db.queries[0], "DISTINCT ON (path)") || db.args[0][0].([]string)[0] != key {
		t.Fatalf("batch SQL or canonical key: %v %v", db.queries, db.args)
	}

	db = &fakeManualDB{resultRows: [][]any{{"core/00_project_contract", int64(2), int64(0)}, {key, int64(1), int64(4)}, {"stage/video_prompt", int64(0), int64(1)}}}
	list, err := (ManualStore{DB: db}).List(ctx)
	if err != nil || len(list) != 3 || list[0].EffectiveSource != "builtin" || list[0].EffectiveRevision != 2 || list[1].EffectiveSource != "override" || list[1].EffectiveRevision != 4 || list[2].EffectiveSource != "override" {
		t.Fatalf("list effective revisions: %v %v", list, err)
	}
	if strings.Contains(db.queries[0], "body") || !strings.Contains(db.queries[0], "GROUP BY path ORDER BY path") {
		t.Fatalf("list query must only return metadata: %s", db.queries[0])
	}

	db = &fakeManualDB{resultRows: [][]any{{projectContract, "contract", "builtin", int64(1)}, {key, "director", "override", int64(2)}, {"stage/video_prompt", "extra", "override", int64(1)}}}
	out, err := (ManualStore{DB: db}).AssembleStage(ctx, "video_prompt", key+".md")
	if err != nil || !strings.Contains(out, "contract") || !strings.Contains(out, "director") || !strings.HasSuffix(out, "\n\nextra") {
		t.Fatalf("stage assembly: %s %v", out, err)
	}
	queried := db.args[0][0].([]string)
	if len(queried) != 3 || queried[0] != projectContract || queried[1] != key || queried[2] != "stage/video_prompt" {
		t.Fatalf("stage query order: %v", queried)
	}
}

func TestCombatManualSelectionAndOverride(t *testing.T) {
	if got := combatManualKeys("平静对话"); len(got) != 0 {
		t.Fatalf("non-combat selected: %v", got)
	}
	if got := combatManualKeys("拔剑"); len(got) != 0 {
		t.Fatalf("single hit selected: %v", got)
	}
	keys := combatManualKeys("御剑交锋，雷霆刀剑与拳掌相接")
	if len(keys) != 7 || keys[0] != "library/combat/screen-rehearsal" || keys[1] != "core/effect_continuity.md" || keys[2] != "library/combat/unarmed-styles" || keys[6] != "library/combat/sword-styles" {
		t.Fatalf("combat selection order or limit: %v", keys)
	}
	ctx := context.Background()
	base := [][]any{{projectContract, "contract", "builtin", int64(1)}, {"core/40_storyboard_director", "director", "builtin", int64(1)}}
	for _, key := range keys {
		base = append(base, []any{key, "body " + key, "builtin", int64(1)})
	}
	req := StageRequest{Stage: "storyboard", StoryText: "御剑交锋，雷霆刀剑与拳掌相接"}
	out, err := (ManualStore{DB: &fakeManualDB{resultRows: base}}).AssembleTextSystem(ctx, req)
	if err != nil || !strings.Contains(out, "body library/combat/screen-rehearsal") || !strings.Contains(out, "body core/effect_continuity.md") {
		t.Fatalf("triggered storyboard must receive the updated action manuals: %v", err)
	}
	base = append(base, []any{"library/combat", "my combat", "override", int64(1)})
	db := &fakeManualDB{resultRows: base}
	out, err = (ManualStore{DB: db}).AssembleTextSystem(ctx, req)
	if err != nil || !strings.Contains(out, "my combat") || strings.Contains(out, "body library/combat/") || strings.Contains(out, "body core/effect_continuity.md") {
		t.Fatalf("override must replace whole group: %v %s", err, out)
	}
	if queried := db.args[0][0].([]string); queried[len(queried)-2] != "library/combat" {
		t.Fatalf("override key not fetched: %v", queried)
	}
	db = &fakeManualDB{resultRows: [][]any{{projectContract, "contract", "builtin", int64(1)}, {"library/combat", "my combat", "override", int64(1)}}}
	out, err = (ManualStore{DB: db}).AssembleTextSystem(ctx, StageRequest{Stage: "storyboard", StoryText: "平静对话"})
	if err != nil || !strings.Contains(out, "my combat") {
		t.Fatalf("custom combat must bypass classifier: %v %s", err, out)
	}
}

func TestAssembleTextSystemSelectionAndOrder(t *testing.T) {
	cases := []struct {
		name string
		req  StageRequest
		keys []string
	}{
		{"outline", StageRequest{Stage: "outline"}, []string{"core/15_prose_policy", "core/12_source_modes", "core/10_outline_architect"}},
		{"entities", StageRequest{Stage: "entities"}, []string{"core/entity_character_design"}},
		{"derivatives", StageRequest{Stage: "derivatives"}, []string{"core/25_derivative_assets"}},
		{"video prompt", StageRequest{Stage: "video_prompt"}, nil},
		{"script ingest", StageRequest{Stage: "script", SourceMode: "script"}, []string{"core/15_prose_policy", "core/12_source_modes", "core/16_script_ingest"}},
		{"script creative", StageRequest{Stage: "script", SourceMode: "novel"}, []string{"core/15_prose_policy", "core/12_source_modes", "core/30_screenwriter"}},
		{"storyboard", StageRequest{Stage: "storyboard", StoryStyle: "wuxia", CinemaStyle: "ozu-low-angle", StoryText: "平静对话"}, []string{"core/40_storyboard_director", "core/47_camera_essentials", "vprompt/performance", "library/cinema/_nature", "library/story/wuxia/narrative", "library/cinema/ozu-low-angle/camera"}},
		{"storyboard no styles", StageRequest{Stage: "storyboard"}, []string{"core/40_storyboard_director", "core/47_camera_essentials", "vprompt/performance", "library/cinema/_nature"}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			rows := [][]any{{projectContract, "contract body", "builtin", int64(1)}}
			for _, key := range tc.keys {
				rows = append(rows, []any{key, "body " + key, "builtin", int64(1)})
			}
			rows = append(rows, []any{"stage/" + tc.req.Stage, "stage body", "override", int64(2)})
			db := &fakeManualDB{resultRows: rows}
			tc.req.BaseSystem, tc.req.HardRules = "base system", "FINAL HARD RULE"
			out, err := (ManualStore{DB: db}).AssembleTextSystem(context.Background(), tc.req)
			if err != nil {
				t.Fatal(err)
			}
			wantKeys := append([]string{projectContract}, tc.keys...)
			wantKeys = append(wantKeys, "stage/"+tc.req.Stage)
			if tc.req.Stage == "storyboard" {
				wantKeys[len(wantKeys)-1] = "library/combat"
				wantKeys = append(wantKeys, "stage/storyboard")
			}
			if len(db.queries) != 1 || !equalStrings(db.args[0][0].([]string), wantKeys) {
				t.Fatalf("expected one batch in Wails order %v, got %v", wantKeys, db.args)
			}
			if !strings.HasPrefix(out, "base system") || !strings.HasSuffix(out, "stage bodyFINAL HARD RULE") {
				t.Fatalf("system order: %s", out)
			}
			last := strings.Index(out, "contract body")
			for _, key := range tc.keys {
				pos := strings.Index(out, "body "+key)
				if pos <= last {
					t.Fatalf("manual out of order: %s", out)
				}
				last = pos
			}
			if strings.Contains(out, tc.req.StoryText) && tc.req.StoryText != "" {
				t.Fatal("story text leaked into system")
			}
		})
	}
}

func TestScriptCombinesOneSelectionPerCategory(t *testing.T) {
	ctx := context.Background()
	s := ManualStore{DB: &fakeManualDB{}}
	ids := []string{"cinema.kinghu-wuxia", "art.ink-wash", "story.wuxia", "era.tang"}
	required, optional, err := s.wailsSelection(ctx, StageRequest{Stage: "script", OptionIDs: ids})
	want := []string{"library/story/wuxia/narrative", "library/era/tang.md", "library/art/ink-wash/style", "library/cinema/kinghu-wuxia/camera"}
	if err != nil || !equalStrings(required, want) || len(optional) != 0 {
		t.Fatalf("unexpected resolved script stack: %v %v %v", required, optional, err)
	}
	for _, invalid := range [][]string{{"story.wuxia", "story.fantasy"}, {"video_profile.seedance"}} {
		if _, _, err := s.wailsSelection(ctx, StageRequest{Stage: "script", OptionIDs: invalid}); !errors.Is(err, ErrInvalidManual) {
			t.Fatalf("invalid selection accepted: %v %v", invalid, err)
		}
	}
}

func TestAssembleTextSystemAddsExplicitAttachments(t *testing.T) {
	custom := "custom/00000000-0000-4000-8000-000000000001.md"
	imported := "h3/example/SKILL.md"
	db := &fakeManualDB{resultRows: [][]any{
		{projectContract, "contract body", "builtin", int64(1)},
		{"core/40_storyboard_director", "legacy body", "builtin", int64(1)},
		{custom, "new attachment", "override", int64(2)},
		{imported, "imported attachment", "builtin", int64(1)},
		{"h3/example/config.json", "raw configuration", "builtin", int64(1)},
		{"stage/storyboard", "legacy stage extra", "override", int64(2)},
	}}
	out, err := (ManualStore{DB: db}).AssembleTextSystem(context.Background(), StageRequest{Stage: "storyboard", HardRules: "hard rules"})
	if err != nil {
		t.Fatal(err)
	}
	last := -1
	for _, text := range []string{"contract body", "legacy body", "new attachment", "imported attachment", "legacy stage extra", "hard rules"} {
		pos := strings.Index(out, text)
		if pos <= last || strings.Count(out, text) != 1 {
			t.Fatalf("expected %q exactly once in order: %s", text, out)
		}
		last = pos
	}
	if strings.Contains(out, "raw configuration") || len(db.queries) != 1 || !strings.Contains(db.queries[0], "stages @> ARRAY[$2::text]") || db.args[0][1] != "storyboard" {
		t.Fatalf("unexpected runtime attachment selection: %q, args %v", out, db.args)
	}
	for _, key := range []string{projectContract, "stage/storyboard", "library/combat", "library/story/wuxia/world.json"} {
		if validManualStages(key, []string{"storyboard"}) {
			t.Errorf("reserved or non-Markdown document accepted: %s", key)
		}
	}
	if validManualStages(custom, []string{"storyboard", "storyboard"}) || validManualStages(custom, []string{"unknown"}) {
		t.Fatal("duplicate or unknown stage accepted")
	}
}

func equalStrings(a, b []string) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i] != b[i] {
			return false
		}
	}
	return true
}

func TestAssembleTextSystemRejectsUntrustedInputs(t *testing.T) {
	for _, req := range []StageRequest{
		{Stage: "combat"},
		{Stage: "storyboard", StoryStyle: "../secret"},
		{Stage: "storyboard", CinemaStyle: "other/camera"},
		{Stage: "script", SourceMode: "script/../../"},
		{Stage: "outline", StoryText: strings.Repeat("x", maxAssembledBytes+1)},
		{Stage: "outline", BaseSystem: strings.Repeat("x", maxManualBytes+1)},
		{Stage: "outline", HardRules: strings.Repeat("x", maxManualBytes+1)},
	} {
		db := &fakeManualDB{}
		if _, err := (ManualStore{DB: db}).AssembleTextSystem(context.Background(), req); !errors.Is(err, ErrInvalidManual) || len(db.queries) != 0 {
			t.Fatalf("invalid request %#v: %v, queries %v", req.Stage, err, db.queries)
		}
	}
	db := &fakeManualDB{resultRows: [][]any{{projectContract, strings.Repeat("x", maxAssembledBytes), "builtin", int64(1)}}}
	if _, err := (ManualStore{DB: db}).AssembleTextSystem(context.Background(), StageRequest{Stage: "outline", BaseSystem: "base", HardRules: "rule"}); !errors.Is(err, ErrInvalidManual) {
		t.Fatalf("oversized final prompt: %v", err)
	}
}

func TestManualImportFromTrustedFS(t *testing.T) {
	key := "core/00_project_contract"
	root := fstest.MapFS{key + ".md": &fstest.MapFile{Data: []byte("real manual")}}
	db := &fakeManualDB{rows: []fakeManualRow{{values: []any{int64(1)}}}}
	store := ManualStore{DB: db}
	if rev, err := store.ImportBuiltin(context.Background(), root, key); err != nil || rev != 1 || db.args[0][2] != "real manual" {
		t.Fatalf("import failed: %d %v", rev, err)
	}
	if _, err := store.ImportBuiltin(context.Background(), fstest.MapFS{}, "../secret"); !errors.Is(err, ErrInvalidManual) {
		t.Fatalf("invalid import path: %v", err)
	}
	if _, err := store.ImportBuiltin(context.Background(), fstest.MapFS{key + ".md": &fstest.MapFile{Data: []byte(strings.Repeat("x", maxManualBytes+1))}}, key); !errors.Is(err, ErrInvalidManual) {
		t.Fatalf("oversized import: %v", err)
	}
	wailsRoot := filepath.Join("..", "..", "..", "..", "ai-drama-studio", "engine", "skills")
	if _, err := os.Stat(filepath.Join(wailsRoot, key+".md")); err == nil {
		realDB := &fakeManualDB{rows: []fakeManualRow{{values: []any{int64(1)}}}}
		realStore := ManualStore{DB: realDB}
		if _, err := realStore.ImportBuiltin(context.Background(), os.DirFS(wailsRoot), key); err != nil || len(realDB.args) != 1 || len(realDB.args[0][2].(string)) == 0 {
			t.Fatalf("import real Wails manual: %v", err)
		}
	}
}
