package httpapi

import (
	"context"
	"encoding/json"
	"fmt"
	"io/fs"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"ai-drama-studio-server/internal/generation"
	"ai-drama-studio-server/internal/skills"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
)

// catalogOnlyDB supplies the published source paths for catalog discovery.
// Assembly of the actual bodies is checked by TestWailsAllCatalogCombinations.
type catalogOnlyDB struct{ paths map[string]bool }
type catalogOnlyRow struct{}
type catalogOnlyRows struct {
	pgx.Rows
	paths []string
	index int
}

func (catalogOnlyRow) Scan(...any) error                                  { return pgx.ErrNoRows }
func (db catalogOnlyDB) QueryRow(context.Context, string, ...any) pgx.Row { return catalogOnlyRow{} }
func (db catalogOnlyDB) Exec(context.Context, string, ...any) (pgconn.CommandTag, error) {
	panic("unexpected write")
}
func (db catalogOnlyDB) Query(_ context.Context, query string, args ...any) (pgx.Rows, error) {
	rows := &catalogOnlyRows{}
	if strings.Contains(query, "FROM skill_manuals") {
		for _, path := range args[0].([]string) {
			if db.paths[path] {
				rows.paths = append(rows.paths, path)
			}
		}
	}
	return rows, nil
}
func (r *catalogOnlyRows) Next() bool {
	if r.index == len(r.paths) {
		return false
	}
	r.index++
	return true
}
func (r *catalogOnlyRows) Scan(dest ...any) error {
	*dest[0].(*string) = r.paths[r.index-1]
	return nil
}
func (r *catalogOnlyRows) Close()     {}
func (r *catalogOnlyRows) Err() error { return nil }

func TestGatewayAllWailsCatalogCombinations(t *testing.T) {
	if os.Getenv("SKILL_EXHAUSTIVE") != "1" {
		t.Skip("set SKILL_EXHAUSTIVE=1 to check every catalog combination")
	}
	root := filepath.Join("..", "..", "..", "..", "ai-drama-studio", "engine", "skills")
	if _, err := os.Stat(root); os.IsNotExist(err) {
		t.Skip("adjacent Wails source checkout not available")
	}
	db := catalogOnlyDB{paths: map[string]bool{}}
	if err := filepath.WalkDir(root, func(path string, entry fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		name, err := filepath.Rel(root, path)
		if err != nil || name == "." {
			return err
		}
		name = filepath.ToSlash(name)
		if entry.IsDir() {
			if entry.Name() == "images" || !strings.Contains(name, "/") && name != "core" && name != "library" && name != "vprompt" {
				return filepath.SkipDir
			}
			return nil
		}
		if skills.ValidManualSourcePath(name) {
			db.paths[skills.CanonicalManualKey(name)] = true
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	if len(db.paths) == 0 {
		t.Fatal("empty source catalog")
	}
	store := skills.ManualStore{DB: db}
	var expected generation.SkillContext
	var streaming bool
	calls := 0
	router := protocolTestRouter(t, func(_ context.Context, req generation.SubmitRequest, emit func([]byte) error) (generation.SubmitResult, error) {
		calls++
		s := req.Skill
		if s == nil || s.Stage != expected.Stage || s.Phase != expected.Phase || s.SourceMode != expected.SourceMode ||
			s.AssetKind != expected.AssetKind || s.Episode != expected.Episode || s.Profile != skills.WailsRemoteProfile ||
			!slices.Equal(s.OptionIDs, expected.OptionIDs) || strings.Contains(string(req.Body), `"skill"`) {
			t.Fatalf("incorrect gateway mapping: got %+v want %+v", s, expected)
		}
		if streaming {
			for _, frame := range []string{
				"data: {\"object\":\"chat.completion.chunk\",\"choices\":[{\"index\":0,\"delta\":{\"content\":\"ok\"}}]}\n\n",
				"data: [DONE]\n\n",
			} {
				if err := emit([]byte(frame)); err != nil {
					t.Fatal(err)
				}
			}
		} else if err := emit([]byte(`{"object":"chat.completion","choices":[{"message":{"role":"assistant","content":"ok"}}]}`)); err != nil {
			t.Fatal(err)
		}
		return generation.SubmitResult{TextProtocolComplete: true}, nil
	})
	type scene struct{ stage, phase, mode, asset string }
	var scenes []scene
	for _, mode := range []string{"", "novel", "idea", "poem", "news", "sequel", "script"} {
		scenes = append(scenes, scene{stage: "outline", mode: mode}, scene{stage: "script", mode: mode})
	}
	scenes = append(scenes, scene{stage: "entities"}, scene{stage: "derivatives"},
		scene{stage: "storyboard", phase: "draft"}, scene{stage: "storyboard", phase: "photography"},
		scene{stage: "storyboard", phase: "direct_photography"},
		scene{stage: "asset_prompt", asset: "character"}, scene{stage: "asset_prompt", asset: "scene"},
		scene{stage: "asset_prompt", asset: "prop"}, scene{stage: "video_prompt", phase: "locked_refinement"})
	for _, sc := range scenes {
		options, err := store.WailsRemoteOptions(t.Context(), sc.stage, sc.phase, sc.mode, sc.asset)
		if err != nil {
			t.Fatal(err)
		}
		groups := map[string][]string{}
		for _, opt := range options {
			groups[opt.Kind] = append(groups[opt.Kind], opt.ID)
		}
		var kinds []string
		for _, kind := range []string{"story", "art", "era", "cinema", "video_profile"} {
			if len(groups[kind]) > 0 {
				kinds = append(kinds, kind)
			}
		}
		episodes := []int{0}
		if sc.stage == "script" {
			episodes = []int{0, 1, 2}
		}
		before := calls
		for _, episode := range episodes {
			var visit func(int, []string)
			visit = func(index int, ids []string) {
				if index < len(kinds) {
					visit(index+1, ids)
					for _, id := range groups[kinds[index]] {
						visit(index+1, append(ids, id))
					}
					return
				}
				// Omit empty fields in the same way a desktop client would.
				skill := map[string]any{"stage": sc.stage}
				if sc.phase != "" {
					skill["phase"] = sc.phase
				}
				if sc.mode != "" {
					skill["source_mode"] = sc.mode
				}
				if sc.asset != "" {
					skill["asset_kind"] = sc.asset
				}
				if episode != 0 {
					skill["episode"] = episode
				}
				if len(ids) > 0 {
					skill["option_ids"] = ids
				}
				expected = generation.SkillContext{Stage: sc.stage, Phase: sc.phase, SourceMode: sc.mode, AssetKind: sc.asset, Episode: episode, OptionIDs: ids}
				encoded, err := json.Marshal(skill)
				if err != nil {
					t.Fatal(err)
				}
				for _, stream := range []bool{false, true} {
					streaming = stream
					body := fmt.Sprintf(`{"model":"public-model","stream":%t,"messages":[{"role":"user","content":"fixture"}],"skill":%s}`, stream, encoded)
					w := httptest.NewRecorder()
					router.ServeHTTP(w, protocolTestRequest("/v1/chat/completions", body))
					if w.Code != http.StatusOK || !strings.Contains(w.Body.String(), "ok") || stream && !strings.Contains(w.Body.String(), "[DONE]") {
						t.Fatalf("gateway %+v episode=%d ids=%v stream=%v: %d %s", sc, episode, ids, stream, w.Code, w.Body)
					}
				}
			}
			visit(0, nil)
		}
		t.Logf("%+v requests=%d cumulative=%d", sc, calls-before, calls)
	}
	t.Logf("TOTAL gateway requests=%d", calls)
}
