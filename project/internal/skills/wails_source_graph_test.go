package skills

import (
	"context"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/jackc/pgx/v5"
)

// sourceGraphDB models the read-only queries used by the scene resolver.
type sourceGraphDB struct {
	fakeManualDB
	manuals map[string]string
}

func (db *sourceGraphDB) QueryRow(context.Context, string, ...any) pgx.Row {
	return fakeManualRow{err: pgx.ErrNoRows}
}

func (db *sourceGraphDB) Query(_ context.Context, query string, args ...any) (pgx.Rows, error) {
	rows := &fakeManualRows{}
	if !strings.Contains(query, "FROM skill_manuals") {
		return rows, nil // no operator edits or uploads
	}
	for _, key := range args[0].([]string) {
		if body := db.manuals[key]; body != "" {
			if strings.Contains(query, "path, body, source, revision") || strings.Contains(query, "m.path, m.body, m.source, m.revision") {
				rows.values = append(rows.values, []any{key, body, "builtin", int64(1)})
			} else {
				rows.values = append(rows.values, []any{key})
			}
		}
	}
	return rows, nil
}

func loadWailsSourceGraph(t *testing.T) *sourceGraphDB {
	t.Helper()
	root := filepath.Join("..", "..", "..", "..", "ai-drama-studio", "engine", "skills")
	if _, err := os.Stat(root); os.IsNotExist(err) {
		t.Skip("adjacent Wails source checkout not available")
	}
	db := &sourceGraphDB{manuals: map[string]string{}}
	err := filepath.WalkDir(root, func(path string, entry fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		name, err := filepath.Rel(root, path)
		if err != nil || name == "." {
			return err
		}
		name = filepath.ToSlash(name)
		if entry.IsDir() {
			if !strings.Contains(name, "/") && name != "core" && name != "library" && name != "vprompt" {
				return filepath.SkipDir
			}
			if entry.Name() == "images" {
				return filepath.SkipDir
			}
			return nil
		}
		if !ValidManualSourcePath(name) {
			return nil
		}
		body, err := os.ReadFile(path)
		if err == nil {
			db.manuals[CanonicalManualKey(name)] = string(body)
		}
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
	if len(db.manuals) == 0 {
		t.Fatal("Wails source fixture is empty")
	}
	return db
}

func TestWailsSourceSceneGraph(t *testing.T) {
	db := loadWailsSourceGraph(t)
	for _, option := range wailsOptions() {
		if strings.TrimSpace(db.manuals[CanonicalManualKey(option.key)]) == "" {
			t.Errorf("catalog option %s has no source %s", option.ID, option.key)
		}
	}
	store := ManualStore{DB: db}
	for _, scene := range []struct{ stage, phase, mode, asset string }{
		{"outline", "", "novel", ""}, {"outline", "", "idea", ""},
		{"outline", "", "script", ""}, {"script", "", "novel", ""},
		{"script", "", "idea", ""}, {"script", "", "poem", ""},
		{"script", "", "news", ""}, {"script", "", "sequel", ""},
		{"script", "", "script", ""}, {"entities", "", "", ""},
		{"derivatives", "", "", ""}, {"storyboard", "draft", "", ""},
		{"storyboard", "photography", "", ""}, {"storyboard", "direct_photography", "", ""},
		{"asset_prompt", "", "", "character"}, {"asset_prompt", "", "", "scene"},
		{"asset_prompt", "", "", "prop"}, {"video_prompt", "locked_refinement", "", ""},
	} {
		options, err := store.WailsRemoteOptions(t.Context(), scene.stage, scene.phase, scene.mode, scene.asset)
		if err != nil {
			t.Fatalf("catalog %+v: %v", scene, err)
		}
		var expected string
		switch {
		case scene.stage == "outline" && scene.mode != "script", scene.stage == "script" && scene.mode != "script", scene.stage == "entities":
			expected = "story.drama"
		case scene.stage == "storyboard" && scene.phase != "draft":
			expected = "cinema.nolan-imax"
		case scene.stage == "asset_prompt":
			expected = "art.ink-wash"
		case scene.stage == "video_prompt":
			expected = "video_profile.generic"
		}
		if expected != "" {
			found := false
			for _, option := range options {
				found = found || option.ID == expected
			}
			if !found {
				t.Errorf("catalog %+v missing %s", scene, expected)
			}
		}
		ids := []string{""}
		for _, option := range options {
			ids = append(ids, option.ID)
		}
		for _, id := range ids {
			req := StageRequest{Profile: WailsRemoteProfile, Stage: scene.stage, Phase: scene.phase, SourceMode: scene.mode, AssetKind: scene.asset}
			if id != "" {
				req.OptionIDs = []string{id}
			}
			var trace SkillTrace
			trace.EnableContextManifest()
			req.Trace = &trace
			if _, err := store.AssembleTextSystem(t.Context(), req); err != nil {
				t.Errorf("scene %+v option %q: %v", scene, id, err)
			} else if len(trace.ManifestHeaders()) == 0 {
				t.Errorf("scene %+v option %q: missing manifest", scene, id)
			}
		}
	}
	for _, req := range []StageRequest{
		{Profile: WailsRemoteProfile, Stage: "script", SourceMode: "novel", Episode: 1, OptionIDs: []string{"story.drama", "art.ink-wash", "era.tang", "cinema.nolan-imax"}},
		{Profile: WailsRemoteProfile, Stage: "entities", OptionIDs: []string{"story.drama", "art.ink-wash", "era.tang"}},
		{Profile: WailsRemoteProfile, Stage: "asset_prompt", AssetKind: "scene", OptionIDs: []string{"story.drama", "art.ink-wash", "era.tang", "cinema.nolan-imax"}},
	} {
		if _, err := store.AssembleTextSystem(t.Context(), req); err != nil {
			t.Errorf("combined scene %s: %v", req.Stage, err)
		}
	}
	if _, err := store.AssembleTextSystem(t.Context(), StageRequest{Profile: WailsRemoteProfile, Stage: "storyboard", Phase: "draft", OptionIDs: []string{"cinema.nolan-imax"}}); err == nil {
		t.Error("draft accepted a photography option")
	}
}
