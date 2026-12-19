package skills

import (
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/jackc/pgx/v5/pgconn"
)

func TestWorkbenchBuiltinEditFiltersCatalogAndLegacyRequests(t *testing.T) {
	ctx := context.Background()
	db := &fakeManualDB{
		tag:            pgconn.NewCommandTag("INSERT 0 1"),
		metadataRows:   [][]any{{"story.wuxia", "新武侠", "侧重剧本", []string{"script"}}},
		metadataStages: map[string][]string{"story.wuxia": {"script"}},
		resultRows:     [][]any{{"library/story/wuxia/narrative"}},
	}
	s := ManualStore{DB: db}
	edit := WorkbenchEdit{Label: " 新武侠 ", Suggestion: "侧重剧本", Stages: []string{"script"}}
	if err := s.EditWorkbenchSkill(ctx, testUploadUUID, "story.wuxia", edit); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(db.queries[1], "ON CONFLICT (option_id)") || db.args[1][0] != "story.wuxia" || db.args[1][1] != "新武侠" {
		t.Fatalf("did not preserve builtin ID: %v", db.args[1])
	}
	options, err := s.WailsOptions(ctx, "script")
	if err != nil || len(options) != 1 || options[0].ID != "story.wuxia" || options[0].Label != "新武侠" {
		t.Fatalf("wrong script options: %+v %v", options, err)
	}
	options, err = s.WailsOptions(ctx, "storyboard")
	if err != nil || len(options) != 0 {
		t.Fatalf("binding was ignored: %+v %v", options, err)
	}
	for _, req := range []StageRequest{{Stage: "storyboard", OptionIDs: []string{"story.wuxia"}}, {Stage: "storyboard", StoryStyle: "wuxia"}} {
		if _, err := s.AssembleTextSystem(ctx, req); !errors.Is(err, ErrInvalidManual) {
			t.Fatalf("stage bypass %+v %v", req, err)
		}
	}
	if err := s.EditWorkbenchSkill(ctx, testUploadUUID, "workflow.outline", edit); !errors.Is(err, ErrSkillNotEditable) {
		t.Fatalf("workflow edit error: %v", err)
	}
}

func TestWorkbenchUploadEditDoesNotReplaceContent(t *testing.T) {
	db := &fakeManualDB{rows: []fakeManualRow{{values: []any{"story"}}}, tag: pgconn.NewCommandTag("INSERT 0 1")}
	s := ManualStore{DB: db}
	if err := s.EditWorkbenchSkill(context.Background(), testUploadUUID, uploadedSkillID(testUploadUUID), WorkbenchEdit{Label: "更新标题", Suggestion: "新描述", Stages: []string{"script"}}); err != nil {
		t.Fatal(err)
	}
	query := db.queries[len(db.queries)-1]
	if !strings.Contains(query, "deleted_at IS NULL") || !strings.Contains(query, "skill_upload.edited") || strings.Contains(query, "markdown") || strings.Contains(query, "preview") {
		t.Fatalf("wrong metadata edit query: %s", query)
	}
}
