package skills

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"image"
	"image/png"
	"strings"
	"testing"
	"testing/fstest"

	"github.com/jackc/pgx/v5/pgconn"
)

func TestWailsCatalogReturnsAvailableMetadataOnly(t *testing.T) {
	db := &fakeManualDB{resultRows: [][]any{{"library/story/wuxia/narrative"}, {"library/cinema/kinghu-wuxia/camera"}, {"vprompt/seedance"}}}
	items, err := (ManualStore{DB: db}).WailsOptions(context.Background(), "video_prompt")
	if err != nil || len(items) != 2 || items[0].ID != "story.wuxia" || items[1].ID != "cinema.kinghu-wuxia" {
		t.Fatalf("unexpected items: %+v, %v", items, err)
	}
	encoded, _ := json.Marshal(items)
	if strings.Contains(string(encoded), "library/") || strings.Contains(string(encoded), "seedance") {
		t.Fatalf("leaked key or incomplete video option: %s", encoded)
	}
}

func TestWailsExplicitOptionsResolveAndTraceEffectiveManuals(t *testing.T) {
	db := &fakeManualDB{resultRows: [][]any{
		{"vprompt/seedance", "protocol", "override", int64(3)},
		{"vprompt/performance", "acting", "builtin", int64(1)},
		{"library/story/fantasy/narrative", "genre", "builtin", int64(2)},
	}}
	store := ManualStore{DB: db}
	var trace SkillTrace
	req := StageRequest{Stage: "video_prompt", OptionIDs: []string{"story.fantasy", "video_profile.seedance"}, Trace: &trace}
	prompt, err := store.AssembleTextSystem(context.Background(), req)
	if err != nil || !strings.Contains(prompt, "protocol") || !strings.Contains(prompt, "acting") || !strings.Contains(prompt, "genre") || len(trace.Manuals) != 3 || trace.Manuals[0].Revision != 3 || trace.Recognition.CombatHint {
		t.Fatalf("unexpected assembly/trace: %+v; %v", trace, err)
	}
	for _, req := range []StageRequest{
		{Stage: "outline", OptionIDs: []string{"video_profile.seedance"}},
		{Stage: "storyboard", OptionIDs: []string{"story.wuxia", "story.fantasy"}},
		{Stage: "storyboard", StoryStyle: "wuxia", OptionIDs: []string{"story.fantasy"}},
		{Stage: "video_prompt", OptionIDs: []string{"../../private"}},
		{Stage: "asset_prompt", AssetKind: "unknown"},
	} {
		if _, err := (ManualStore{DB: &fakeManualDB{}}).AssembleTextSystem(context.Background(), req); !errors.Is(err, ErrInvalidManual) {
			t.Fatalf("accepted invalid selection %+v: %v", req, err)
		}
	}
	if _, err := store.AssembleTextSystem(context.Background(), StageRequest{Stage: "video_prompt", OptionIDs: []string{"video_profile.kling"}}); !errors.Is(err, ErrWailsOptionUnavailable) {
		t.Fatalf("missing manual silently accepted: %v", err)
	}
}

func TestWailsAssetSelectionUsesOptionalTypeAndEra(t *testing.T) {
	db := &fakeManualDB{resultRows: [][]any{
		{"core/50_asset_prompt_adapter", "asset general", "builtin", int64(1)},
		{"library/art/photoreal-wuxia/style", "art style", "builtin", int64(1)},
		{"library/era/tang.md", "Tang era guide", "builtin", int64(1)},
		{"library/art/photoreal-wuxia/art_prompt/art_character_derivative", "character variant", "builtin", int64(1)},
	}}
	out, err := (ManualStore{DB: db}).AssembleTextSystem(context.Background(), StageRequest{
		Stage: "asset_prompt", AssetKind: "character_derivative", OptionIDs: []string{"era.tang", "art.photoreal-wuxia"},
	})
	for _, text := range []string{"asset general", "art style", "Tang era guide", "character variant"} {
		if err != nil || !strings.Contains(out, text) {
			t.Fatalf("missing %s: %v", text, err)
		}
	}
}

func TestWailsStoryboardRecognitionAndOverrideTrace(t *testing.T) {
	var trace SkillTrace
	db := &fakeManualDB{resultRows: [][]any{
		{"library/combat", "operator override", "override", int64(4)},
		{"library/combat/combat-core", "hidden by override", "builtin", int64(1)},
	}}
	out, err := (ManualStore{DB: db}).AssembleTextSystem(context.Background(), StageRequest{Stage: "storyboard", StoryText: "剑客交锋", Trace: &trace})
	if err != nil || !trace.Recognition.CombatHint || len(trace.Manuals) != 1 || trace.Manuals[0].Path != "library/combat" || strings.Contains(out, "hidden by override") {
		t.Fatalf("recognition or actual revision incorrect: %+v, %v", trace, err)
	}
}

func TestWailsPreviewAllowlistAndValidation(t *testing.T) {
	var buf bytes.Buffer
	if err := png.Encode(&buf, image.NewRGBA(image.Rect(0, 0, 1, 1))); err != nil {
		t.Fatal(err)
	}
	root := fstest.MapFS{
		"story.wuxia.png": {Data: buf.Bytes()}, "private.md": {Data: []byte("private")},
		"story.unknown.png": {Data: buf.Bytes()}, "story.fantasy.mp4": {Data: buf.Bytes()},
	}
	previews, err := loadWailsPreviews(root)
	if err != nil || !previews.Has("story.wuxia") || len(previews.assets) != 1 {
		t.Fatalf("unexpected previews: %v", err)
	}
	root["story.fantasy.jpg"] = &fstest.MapFile{Data: buf.Bytes()}
	if _, err := loadWailsPreviews(root); err == nil {
		t.Fatal("accepted PNG disguised as JPEG")
	}
}

type captureSkillRunWriter struct{ args []any }

func (w *captureSkillRunWriter) Exec(_ context.Context, _ string, args ...any) (pgconn.CommandTag, error) {
	w.args = args
	return pgconn.NewCommandTag("INSERT 0 1"), nil
}

func TestSkillRunPersistsOnlyEffectiveMetadata(t *testing.T) {
	var trace SkillTrace
	trace.add(Manual{Path: "library/story/wuxia/narrative", Source: "override", Revision: 2, Body: "private sentence"})
	trace.Recognition.CombatHint = true
	w := &captureSkillRunWriter{}
	if err := SaveSkillRun(context.Background(), w, SkillRun{JobID: "job-id", Stage: "storyboard", SkillTrace: trace}); err != nil {
		t.Fatal(err)
	}
	if len(w.args) != 6 || w.args[0] != "job-id" || w.args[1] != "storyboard" || w.args[4] != true || w.args[2].([]string) == nil {
		t.Fatalf("unexpected persistence args: %v", w.args)
	}
	if got := string(w.args[5].([]byte)); got != `[{"path":"library/story/wuxia/narrative","source":"override","revision":2}]` {
		t.Fatalf("unexpected persisted metadata: %s", got)
	}
}
