package httpapi

import (
	"context"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"ai-drama-studio-server/internal/apikey"
	"ai-drama-studio-server/internal/auth"
	"ai-drama-studio-server/internal/generation"
	"ai-drama-studio-server/internal/skills"
	"github.com/gin-gonic/gin"
)

type wailsSkillStub struct{}

type workbenchActionStub struct {
	wailsSkillStub
	input skills.WorkbenchUpload
}

func (s *workbenchActionStub) WorkbenchManuals(_ context.Context, id string) ([]skills.WorkbenchManual, error) {
	if id != "story.wuxia" {
		return nil, skills.ErrManualMissing
	}
	return []skills.WorkbenchManual{{Name: "narrative.md", Available: true, Markdown: "# private guide"}}, nil
}

func (s *workbenchActionStub) CreateWorkbenchUpload(_ context.Context, _ string, input skills.WorkbenchUpload) (string, error) {
	s.input = input
	return "custom.1", nil
}

func (s *workbenchActionStub) DeleteWorkbenchUpload(_ context.Context, _ string, id string) error {
	if id == "story.wuxia" {
		return skills.ErrBuiltinSkill
	}
	return nil
}

func (s *workbenchActionStub) UploadedSkillPreview(context.Context, string) (skills.WailsPreview, error) {
	return skills.WailsPreview{}, skills.ErrManualMissing
}

func (s *workbenchActionStub) EditWorkbenchSkill(_ context.Context, _ string, id string, edit skills.WorkbenchEdit) error {
	if id == "workflow.outline" {
		return skills.ErrSkillNotEditable
	}
	if edit.Label != "new title" || edit.Suggestion != "description" || edit.Stages[0] != "storyboard" {
		return skills.ErrInvalidManual
	}
	return nil
}

func (s *workbenchActionStub) SaveWorkbenchManual(_ context.Context, _ string, id string, edit skills.WorkbenchManualEdit) error {
	if edit.Version == "builtin:1" {
		return skills.ErrRevisionConflict
	}
	if id != "story.wuxia" || edit.ManualKey != "library/story/wuxia/narrative" || edit.Markdown != "# Updated" {
		return skills.ErrInvalidManual
	}
	return nil
}

func TestWorkbenchManualAndMutationContract(t *testing.T) {
	gin.SetMode(gin.TestMode)
	router := gin.New()
	stub := &workbenchActionStub{}
	registerSkillWorkbenchCatalog(router.Group("/api/v1/admin"), stub, stub)
	for _, tc := range []struct {
		method, path, body, contains string
		status                       int
	}{
		{"GET", "/story.wuxia", "", "# private guide", 200},
		{"GET", "/unknown", "", "NOT_FOUND", 404},
		{"POST", "", `{"kind":"art","label":"style","suggestion":"use","markdown":"guide","preview_base64":"AQID","stages":["asset_prompt"]}`, `"id":"custom.1"`, 201},
		{"POST", "", `{"kind":"art","path":"arbitrary"}`, "INVALID_INPUT", 422},
		{"POST", "", `{"preview_base64":"data:image/png;base64,AQID"}`, "INVALID_INPUT", 422},
		{"POST", "", `{"stages":null}`, "INVALID_INPUT", 422},
		{"POST", "", `{"stages":[]}`, "INVALID_INPUT", 422},
		{"DELETE", "/story.wuxia", "", "BUILTIN_SKILL", 409},
		{"PATCH", "/story.wuxia", `{"label":"new title","suggestion":"description","stages":["storyboard"]}`, "", 204},
		{"PATCH", "/story.wuxia", `{"label":"new title","suggestion":"description","stages":[],"markdown":"cannot edit"}`, "INVALID_INPUT", 422},
		{"PATCH", "/workflow.outline", `{"label":"new title","suggestion":"description","stages":["storyboard"]}`, "SKILL_NOT_EDITABLE", 409},
		{"PUT", "/story.wuxia/manual", `{"manual_key":"library/story/wuxia/narrative","version":"override:2","markdown":"# Updated"}`, "", 204},
		{"PUT", "/story.wuxia/manual", `{"manual_key":"library/story/wuxia/narrative","version":"builtin:1","markdown":"# Updated"}`, "CONFLICT", 409},
		{"DELETE", "/custom.1", "", "", 204},
	} {
		rec := httptest.NewRecorder()
		router.ServeHTTP(rec, httptest.NewRequest(tc.method, "/api/v1/admin/skill-catalog"+tc.path, strings.NewReader(tc.body)))
		if rec.Code != tc.status || !strings.Contains(rec.Body.String(), tc.contains) {
			t.Errorf("%s %s: %d %s", tc.method, tc.path, rec.Code, rec.Body.String())
		}
	}
	if stub.input.Kind != "art" || stub.input.Markdown != "guide" || string(stub.input.Preview) != "\x01\x02\x03" || len(stub.input.Stages) != 1 || stub.input.Stages[0] != "asset_prompt" {
		t.Fatal("incorrect upload decoding")
	}
}

func (wailsSkillStub) WailsOptions(_ context.Context, stage string) ([]skills.WailsOption, error) {
	if stage != "storyboard" {
		return nil, skills.ErrInvalidManual
	}
	return []skills.WailsOption{{ID: "story.wuxia", Kind: "story", Label: "武侠"}}, nil
}

func (wailsSkillStub) Has(id string) bool { return id == "story.wuxia" }

func (s wailsSkillStub) Get(id string) (skills.WailsPreview, bool) {
	return skills.WailsPreview{Data: []byte("image sample"), MIME: "image/png"}, s.Has(id)
}

func (wailsSkillStub) ListSkillRuns(_ context.Context, stage string, limit, offset int) ([]skills.SkillRun, bool, error) {
	if stage != "storyboard" || limit != 10 || offset != 20 {
		return nil, false, skills.ErrInvalidManual
	}
	return []skills.SkillRun{{Stage: stage, JobID: "job-id", OptionIDs: []string{"story.wuxia"}}}, true, nil
}

func (wailsSkillStub) WorkbenchCatalog(context.Context) ([]skills.WorkbenchCategory, error) {
	return []skills.WorkbenchCategory{{ID: "story", Items: []skills.WorkbenchItem{
		{ID: "story.wuxia", Label: "武侠", Suggestion: "江湖叙事"},
		{ID: "story.fantasy", Label: "玄幻", Suggestion: "自定义世界"},
	}}}, nil
}

func TestWailsSkillRouteContract(t *testing.T) {
	gin.SetMode(gin.TestMode)
	router := gin.New()
	registerWailsSkillRoutes(router.Group("/api/v1"), wailsSkillStub{}, wailsSkillStub{})
	registerWailsSkillRoutes(router.Group("/v1"), wailsSkillStub{}, wailsSkillStub{})
	registerSkillRunRoutes(router.Group("/api/v1/admin"), wailsSkillStub{})
	registerSkillWorkbenchCatalog(router.Group("/api/v1/admin"), wailsSkillStub{}, wailsSkillStub{})
	for _, tc := range []struct {
		path, contains string
		status         int
	}{
		{"/api/v1/skills/stages", `"asset_prompt"`, 200},
		{"/api/v1/skills/options?stage=storyboard", `"preview_url":"/api/v1/skills/previews/story.wuxia"`, 200},
		{"/v1/skills/options?stage=storyboard", `"preview_url":"/v1/skills/previews/story.wuxia"`, 200},
		{"/api/v1/skills/options?stage=invalid", `"INVALID_INPUT"`, 422},
		{"/api/v1/skills/previews/story.wuxia", "image sample", 200},
		{"/api/v1/skills/previews/core-contract", `"NOT_FOUND"`, 404},
		{"/api/v1/admin/skill-runs?stage=storyboard&limit=10&offset=20", `"has_more":true`, 200},
		{"/api/v1/admin/skill-catalog", `"preview_url":"/api/v1/admin/skill-catalog/previews/story.wuxia"`, 200},
		{"/api/v1/admin/skill-catalog", `"label":"玄幻","suggestion":"自定义世界","stages":null}`, 200},
		{"/api/v1/admin/skill-catalog/previews/story.wuxia", "image sample", 200},
		{"/api/v1/admin/skill-catalog/previews/story.fantasy", `"NOT_FOUND"`, 404},
	} {
		rec := httptest.NewRecorder()
		router.ServeHTTP(rec, httptest.NewRequest("GET", tc.path, nil))
		if rec.Code != tc.status || !strings.Contains(rec.Body.String(), tc.contains) || strings.Contains(rec.Body.String(), `"body":`) {
			t.Errorf("%s: %d %s", tc.path, rec.Code, rec.Body.String())
		}
		if tc.contains == "image sample" && (rec.Header().Get("Content-Type") != "image/png" || rec.Header().Get("X-Content-Type-Options") != "nosniff") {
			t.Errorf("unexpected image headers %v", rec.Header())
		}
	}
}

func TestWailsSkillAuthenticationAndLegacyRemoval(t *testing.T) {
	logger := slog.New(slog.NewTextHandler(io.Discard, nil))
	store := skills.NewManualStore(nil)
	router := NewBusinessRouter(logger, func(context.Context) error { return nil }, &auth.Service{}, BusinessServices{
		Manuals: &store, Keys: &apikey.Service{}, Generation: &generation.Service{},
	})
	for _, tc := range []struct {
		method, path string
		status       int
	}{
		{"GET", "/api/v1/skills/stages", 401}, {"GET", "/v1/skills/stages", 401},
		{"GET", "/api/v1/skills/previews/story.wuxia", 401}, {"GET", "/api/v1/admin/skill-runs", 401},
		{"GET", "/api/v1/admin/skill-catalog", 401}, {"GET", "/api/v1/admin/skill-catalog/previews/story.wuxia", 401},
		{"POST", "/api/v1/admin/skill-catalog", 401},
		{"GET", "/api/v1/admin/skill-catalog/story.wuxia", 401},
		{"DELETE", "/api/v1/admin/skill-catalog/story.wuxia", 401},
		{"PATCH", "/api/v1/admin/skill-catalog/story.wuxia", 401},
		{"PUT", "/api/v1/admin/skill-catalog/story.wuxia/manual", 401},
		{"GET", "/api/v1/skills/options/story.wuxia", 404},
		{"GET", "/api/v1/admin/skills", 404}, {"POST", "/api/v1/admin/skills", 404},
		{"GET", "/api/v1/admin/manuals", 404}, {"PUT", "/api/v1/admin/manuals", 404},
	} {
		rec := httptest.NewRecorder()
		router.ServeHTTP(rec, httptest.NewRequest(tc.method, tc.path, nil))
		if rec.Code != tc.status {
			t.Errorf("%s %s: expected %d, got %d", tc.method, tc.path, tc.status, rec.Code)
		}
	}
	status, code, _ := generationErrorDetails(skills.ErrWailsOptionUnavailable)
	if status != http.StatusUnprocessableEntity || code != "SKILL_OPTION_UNAVAILABLE" {
		t.Fatalf("unexpected stale option error: %d %s", status, code)
	}
}
