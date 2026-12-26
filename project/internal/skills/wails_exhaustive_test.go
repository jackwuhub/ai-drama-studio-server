package skills

import (
	"fmt"
	"os"
	"strconv"
	"strings"
	"testing"
)

type exhaustiveScene struct{ stage, phase, mode, asset string }

func allWailsScenes() []exhaustiveScene {
	var scenes []exhaustiveScene
	for _, mode := range []string{"", "novel", "idea", "poem", "news", "sequel", "script"} {
		scenes = append(scenes, exhaustiveScene{stage: "outline", mode: mode}, exhaustiveScene{stage: "script", mode: mode})
	}
	return append(scenes, exhaustiveScene{stage: "entities"}, exhaustiveScene{stage: "derivatives"},
		exhaustiveScene{stage: "storyboard", phase: "draft"}, exhaustiveScene{stage: "storyboard", phase: "photography"},
		exhaustiveScene{stage: "storyboard", phase: "direct_photography"},
		exhaustiveScene{stage: "asset_prompt", asset: "character"}, exhaustiveScene{stage: "asset_prompt", asset: "scene"},
		exhaustiveScene{stage: "asset_prompt", asset: "prop"}, exhaustiveScene{stage: "video_prompt", phase: "locked_refinement"})
}

// TestWailsAllCatalogCombinations expands the live catalog, including the
// unselected value for each kind. Enable explicitly because it assembles a
// large number of real manuals. No model or database connection is used.
func TestWailsAllCatalogCombinations(t *testing.T) {
	if os.Getenv("SKILL_EXHAUSTIVE") != "1" {
		t.Skip("set SKILL_EXHAUSTIVE=1 to run every catalog combination")
	}
	db := loadWailsSourceGraph(t)
	store := ManualStore{DB: db}
	limit, _ := strconv.Atoi(os.Getenv("SKILL_EXHAUSTIVE_LIMIT"))
	total, failures := 0, 0
	for _, sc := range allWailsScenes() {
		if limit > 0 && total >= limit {
			break
		}
		options, err := store.WailsRemoteOptions(t.Context(), sc.stage, sc.phase, sc.mode, sc.asset)
		if err != nil {
			t.Fatalf("catalog %+v: %v", sc, err)
		}
		groups := make(map[string][]string)
		byID := make(map[string]WailsOption)
		for _, opt := range options {
			groups[opt.Kind] = append(groups[opt.Kind], opt.ID)
			byID[opt.ID] = opt
		}
		var kinds []string
		for _, kind := range []string{"story", "art", "era", "cinema", "video_profile"} {
			if len(groups[kind]) > 0 {
				kinds = append(kinds, kind)
			}
		}
		before := total
		episodes := []int{0}
		if sc.stage == "script" {
			episodes = []int{0, 1, 2}
		}
		for _, episode := range episodes {
			var visit func(int, []string)
			visit = func(index int, ids []string) {
				if limit > 0 && total >= limit {
					return
				}
				if index < len(kinds) {
					visit(index+1, ids)
					for _, id := range groups[kinds[index]] {
						visit(index+1, append(ids, id))
					}
					return
				}
				total++
				var trace SkillTrace
				trace.EnableContextManifest()
				req := StageRequest{Profile: WailsRemoteProfile, Stage: sc.stage, Phase: sc.phase,
					SourceMode: sc.mode, AssetKind: sc.asset, Episode: episode, OptionIDs: ids, Trace: &trace}
				prompt, err := store.AssembleTextSystem(t.Context(), req)
				if err != nil || len(trace.ManifestHeaders()) == 0 || prompt == "" && sc.phase != "draft" {
					failures++
					if failures <= 20 {
						t.Errorf("combination %d %+v episode=%d ids=%v: err=%v prompt_bytes=%d", total, sc, episode, ids, err, len(prompt))
					}
					return
				}
				for _, id := range ids {
					opt := byID[id]
					if opt.Kind == "story" && sc.mode == "idea" {
						// Idea scenes intentionally omit the narrative manual.
						continue
					}
					expected := CanonicalManualKey(opt.key)
					if sc.stage == "asset_prompt" && opt.Kind == "story" {
						expected = strings.TrimSuffix(opt.key, "/narrative") + "/world.json"
					}
					found := false
					for _, ref := range trace.Manuals {
						found = found || CanonicalManualKey(ref.Path) == expected
					}
					if !found {
						failures++
						if failures <= 20 {
							t.Errorf("combination %d %+v episode=%d ids=%v: missing selected %s", total, sc, episode, ids, id)
						}
					}
				}
			}
			visit(0, nil)
		}
		t.Run(fmt.Sprintf("%s_%s_%s_%s", sc.stage, sc.phase, sc.mode, sc.asset), func(t *testing.T) {
			t.Logf("tested=%d cumulative=%d failures=%d", total-before, total, failures)
		})
	}
	t.Logf("TOTAL combinations=%d failures=%d limit=%d", total, failures, limit)
}

func TestWailsCatalogRejectsForeignAndDuplicateOptions(t *testing.T) {
	store := ManualStore{DB: loadWailsSourceGraph(t)}
	tested := 0
	for _, sc := range allWailsScenes() {
		options, err := store.WailsRemoteOptions(t.Context(), sc.stage, sc.phase, sc.mode, sc.asset)
		if err != nil {
			t.Fatalf("catalog %+v: %v", sc, err)
		}
		allowed := map[string]bool{}
		for _, opt := range options {
			allowed[opt.ID] = true
		}
		for _, opt := range wailsOptions() {
			ids := []string{opt.ID}
			if allowed[opt.ID] {
				ids = append(ids, opt.ID)
			}
			req := StageRequest{Profile: WailsRemoteProfile, Stage: sc.stage, Phase: sc.phase,
				SourceMode: sc.mode, AssetKind: sc.asset, OptionIDs: ids}
			tested++
			if _, err := store.AssembleTextSystem(t.Context(), req); err == nil {
				t.Errorf("accepted invalid options %+v ids=%v", sc, ids)
			}
		}
	}
	t.Logf("invalid combinations checked=%d", tested)
}
