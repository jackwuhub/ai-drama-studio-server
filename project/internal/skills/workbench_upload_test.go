package skills

import (
	"context"
	"encoding/json"
	"errors"
	"slices"
	"strings"
	"testing"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
)

const testUploadUUID = "00000000-0000-4000-8000-000000000099"

func TestUploadedOptionsAppearOnlyForTheirStageAndAreApplied(t *testing.T) {
	ctx := context.Background()
	id, key := uploadedSkillID(testUploadUUID), uploadedSkillKey(testUploadUUID)
	bound := []string{"storyboard"}
	db := &fakeManualDB{uploadRows: [][]any{{testUploadUUID, "story", "自定义题材", "用途", true, bound}}}
	store := ManualStore{DB: db}
	options, err := store.WailsOptions(ctx, "storyboard")
	if err != nil || len(options) != 1 || options[0].ID != id || !options[0].HasUploadedPreview() {
		t.Fatalf("custom metadata not listed: %+v %v", options, err)
	}
	payload, _ := json.Marshal(options)
	if strings.Contains(string(payload), key) || strings.Contains(string(payload), "用途") {
		t.Fatalf("unexpected private fields: %s", payload)
	}
	if options, err := store.WailsOptions(ctx, "asset_prompt"); err != nil || len(options) != 0 {
		t.Fatalf("custom story offered as asset option: %+v %v", options, err)
	}
	if options, err := store.WailsOptions(ctx, "outline"); err != nil || len(options) != 0 {
		t.Fatalf("option offered to an unbound stage: %+v %v", options, err)
	}
	categories, err := store.WorkbenchCatalog(ctx)
	if err != nil {
		t.Fatal(err)
	}
	var found bool
	for _, group := range categories {
		for _, item := range group.Items {
			if item.ID == id {
				found = true
				if len(item.Stages) != 1 || item.Stages[0].ID != "storyboard" {
					t.Fatalf("wrong workbench stages: %+v", item.Stages)
				}
			}
		}
	}
	if !found {
		t.Fatal("option missing from workbench")
	}
	db.rows = []fakeManualRow{{values: []any{"story", bound}}, {values: []any{"story", bound}}, {values: []any{"story", bound}}, {err: pgx.ErrNoRows}}
	db.resultRows = [][]any{{key, "PRIVATE MARKDOWN", "uploaded", int64(1)}}
	var trace SkillTrace
	out, err := store.AssembleTextSystem(ctx, StageRequest{Stage: "storyboard", OptionIDs: []string{id}, Trace: &trace})
	if err != nil || !strings.Contains(out, "PRIVATE MARKDOWN") || len(trace.Manuals) != 1 || trace.Manuals[0].Source != "uploaded" || !strings.Contains(db.queries[len(db.queries)-1], "deleted_at IS NULL") {
		t.Fatalf("wrong assembly or trace: %+v %v", trace, err)
	}
	if _, err := store.AssembleTextSystem(ctx, StageRequest{Stage: "asset_prompt", AssetKind: "character", OptionIDs: []string{id}}); !errors.Is(err, ErrInvalidManual) {
		t.Fatalf("cross-stage use: %v", err)
	}
	if _, err := store.AssembleTextSystem(ctx, StageRequest{Stage: "outline", OptionIDs: []string{id}}); !errors.Is(err, ErrInvalidManual) {
		t.Fatalf("unbound stage bypass: %v", err)
	}
	if _, err := store.AssembleTextSystem(ctx, StageRequest{Stage: "storyboard", OptionIDs: []string{id}}); !errors.Is(err, ErrWailsOptionUnavailable) {
		t.Fatalf("deleted option not rejected: %v", err)
	}
}

func TestWorkbenchUploadValidationAuditAndManualView(t *testing.T) {
	ctx := context.Background()
	db := &fakeManualDB{tag: pgconn.NewCommandTag("INSERT 0 1")}
	store := ManualStore{DB: db}
	input := WorkbenchUpload{Kind: "art", Label: "复古版画", Suggestion: "做纹理明显的场景图", Markdown: "# private"}
	for _, bad := range []WorkbenchUpload{
		{Kind: "workflow", Label: "x", Suggestion: "s", Markdown: "good"},
		{Kind: "art", Label: "x", Suggestion: "s", Markdown: " \n "},
		{Kind: "art", Label: "x", Suggestion: "s", Markdown: "good", Preview: []byte("fake image")},
	} {
		if _, err := store.CreateWorkbenchUpload(ctx, testUploadUUID, bad); !errors.Is(err, ErrInvalidManual) {
			t.Fatalf("invalid upload: %v", err)
		}
	}
	if len(db.queries) != 0 {
		t.Fatal("invalid input reached storage")
	}
	id, err := store.CreateWorkbenchUpload(ctx, testUploadUUID, input)
	if _, ok := parseUploadedSkillID(id); err != nil || !ok || !strings.Contains(db.queries[1], "skill_upload.created") || strings.Contains(db.queries[1], input.Markdown) {
		t.Fatalf("missing audit or ID: %s %v", id, err)
	}
	if !slices.Equal(db.args[1][8].([]string), []string{"script", "asset_prompt"}) {
		t.Fatal("omitted stages did not default to category")
	}
	if err := store.DeleteWorkbenchUpload(ctx, testUploadUUID, "art.ghibli"); !errors.Is(err, ErrBuiltinSkill) {
		t.Fatalf("built-in delete: %v", err)
	}
	if err := store.DeleteWorkbenchUpload(ctx, testUploadUUID, id); err != nil || !strings.Contains(db.queries[2], "SET deleted_at") {
		t.Fatalf("soft delete: %v", err)
	}
	db.resultRows = [][]any{{"library/art/ghibli/style", "MAIN", "builtin", int64(1)}, {"library/art/ghibli/art_prompt/art_character", "CHARACTER", "override", int64(2)}}
	items, err := store.WorkbenchManuals(ctx, "art.ghibli")
	if err != nil || len(items) != 3 || items[0].Markdown != "MAIN" || items[1].Markdown != "CHARACTER" || items[2].Available {
		t.Fatalf("incorrect manual detail: %+v %v", items, err)
	}
}

func TestUploadStageValidation(t *testing.T) {
	stages, err := uploadStages("story", []string{"video_prompt", "outline"})
	if err != nil || !slices.Equal(stages, []string{"outline", "video_prompt"}) {
		t.Fatalf("wrong selected set: %v %v", stages, err)
	}
	for _, input := range [][]string{{}, {"asset_prompt"}, {"storyboard", "storyboard"}, {""}} {
		if _, err := uploadStages("story", input); !errors.Is(err, ErrInvalidManual) {
			t.Fatalf("accepted invalid stages %v", input)
		}
	}
	stage, _ := wailsStage("script")
	if !(WailsOption{Kind: "story", custom: true}).supportsStage(stage) {
		t.Fatal("legacy NULL stage assignment changed")
	}
}
