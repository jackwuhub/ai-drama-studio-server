package skills

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

func TestWailsRemoteSourceStack(t *testing.T) {
	root, err := filepath.Abs(filepath.Join("..", "..", "..", "..", "ai-drama-studio", "engine", "skills"))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(root); os.IsNotExist(err) {
		t.Skip("adjacent Wails source checkout not available")
	}
	var rows [][]any
	for _, key := range []string{
		projectContract, "core/15_prose_policy", "core/12_source_modes", "core/10_outline_architect", "core/13_idea_development.md",
		"core/16_script_ingest", "core/17_script_split", "core/30_screenwriter", "core/entity_character_design", "core/25_derivative_assets",
		"core/actor_performance.md", "library/directing/rhythm-curve.md", "library/directing/satisfaction-matrix.md", "library/directing/villain-design.md",
		"library/directing/opening-rules.md", "library/story/drama/narrative", "library/story/drama/world.json", "library/art/ink-wash/style",
		"library/era/tang.md",
	} {
		name := key
		if filepath.Ext(name) == "" {
			name += ".md"
		}
		body, err := os.ReadFile(filepath.Join(root, name))
		if err != nil {
			t.Fatalf("read Wails fixture %s: %v", name, err)
		}
		rows = append(rows, []any{key, string(body), "builtin", int64(1)})
	}
	for _, tc := range []struct {
		name     string
		req      StageRequest
		included []string
		excluded []string
	}{
		{"novel outline", StageRequest{Stage: "outline", SourceMode: "novel", OptionIDs: []string{"story.drama"}}, []string{"文本交付边界", "大纲与剧本的语体", "全剧节奏波形", "world_baseline"}, []string{"单集微结构（1-3分钟）"}},
		{"idea outline", StageRequest{Stage: "outline", SourceMode: "idea", OptionIDs: []string{"story.drama"}}, []string{"大纲先兑现故事承诺", "全剧节奏波形"}, []string{"core/10_outline_architect", "core/15_prose_policy", "library/story/drama/narrative", "world_baseline", "剧本将事件展开为连续演出"}},
		{"first episode", StageRequest{Stage: "script", SourceMode: "novel", Episode: 1, OptionIDs: []string{"art.ink-wash"}}, []string{"单集微结构（1-3分钟）", "library/directing/opening-rules.md", "configuration_label"}, []string{"全剧节奏波形"}},
		{"later episode", StageRequest{Stage: "script", SourceMode: "novel", Episode: 2}, []string{"单集微结构（1-3分钟）"}, []string{"library/directing/opening-rules.md"}},
		{"split", StageRequest{Stage: "outline", SourceMode: "script"}, []string{"non_writing_contract", "core/17_script_split"}, []string{"core/30_screenwriter", "core/12_source_modes", "core/15_prose_policy"}},
		{"ingest", StageRequest{Stage: "script", SourceMode: "script"}, []string{"non_writing_contract", "core/16_script_ingest"}, []string{"core/30_screenwriter", "core/12_source_modes"}},
		{"entity", StageRequest{Stage: "entities", OptionIDs: []string{"story.drama", "art.ink-wash", "era.tang"}}, []string{"asset_medium", "genre_intro", "library/era/tang.md"}, []string{projectContract}},
		{"variants", StageRequest{Stage: "derivatives"}, []string{"core/25_derivative_assets", "non_writing_contract"}, []string{"core/entity_character_design", "library/art/ink-wash/style"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var trace SkillTrace
			tc.req.Trace, tc.req.Profile = &trace, WailsRemoteProfile
			out, err := (ManualStore{DB: &fakeManualDB{resultRows: rows}}).AssembleTextSystem(t.Context(), tc.req)
			if err != nil || out == "" {
				t.Fatalf("assembly failed: %v", err)
			}
			var refs []string
			for _, ref := range trace.Manuals {
				refs = append(refs, ref.Path, ref.Part)
			}
			for _, item := range tc.included {
				if !slices.Contains(refs, item) && !strings.Contains(out, item) {
					t.Errorf("missing %s; refs=%v", item, refs)
				}
			}
			for _, item := range tc.excluded {
				if slices.Contains(refs, item) || strings.Contains(out, item) {
					t.Errorf("unrelated %s was included", item)
				}
			}
		})
	}
}

func TestWailsRemoteDirectDraftDoesNotInsertLegacyHandbooks(t *testing.T) {
	var trace SkillTrace
	out, err := (ManualStore{}).AssembleTextSystem(t.Context(), StageRequest{
		Profile: WailsRemoteProfile, Stage: "storyboard", Phase: "draft", BaseSystem: "existing Wails draft contract", Trace: &trace,
	})
	if err != nil || out != "existing Wails draft contract" || len(trace.Manuals) != 0 {
		t.Fatalf("changed desktop direct draft: %v %+v", err, trace)
	}
}

func TestWailsRemoteRequiresDerivativeHandbook(t *testing.T) {
	store := ManualStore{DB: &fakeManualDB{resultRows: [][]any{{projectContract, "contract", "builtin", int64(1)}}}}
	if _, err := store.AssembleTextSystem(t.Context(), StageRequest{Profile: WailsRemoteProfile, Stage: "derivatives"}); err != ErrWailsOptionUnavailable {
		t.Fatalf("missing derivative handbook accepted: %v", err)
	}
}
