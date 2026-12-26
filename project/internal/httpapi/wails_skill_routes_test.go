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
	"github.com/jackc/pgx/v5/pgxpool"
)

type wailsSkillStub struct{}

const standaloneSkillPath = "h3/standalone/reference.yaml"

func (wailsSkillStub) WorkbenchManuals(_ context.Context, id string) ([]skills.WorkbenchManual, error) {
	if id != "story.wuxia" {
		return nil, skills.ErrManualMissing
	}
	return []skills.WorkbenchManual{{Name: "narrative.md", Available: true, Markdown: "# private guide", Editable: true}}, nil
}

func (wailsSkillStub) UploadedSkillPreview(_ context.Context, id string) (skills.WailsPreview, error) {
	if id != "custom.1" {
		return skills.WailsPreview{}, skills.ErrManualMissing
	}
	return skills.WailsPreview{Data: []byte("uploaded image"), MIME: "image/jpeg"}, nil
}

func (wailsSkillStub) Library(context.Context) (skills.ManualLibrary, error) {
	return skills.ManualLibrary{Items: []skills.ManualSummary{{Path: standaloneSkillPath}}}, nil
}

func (wailsSkillStub) Document(_ context.Context, path string) (skills.ManualDocument, error) {
	if path != standaloneSkillPath {
		return skills.ManualDocument{}, skills.ErrManualMissing
	}
	return skills.ManualDocument{Path: path, Body: "reference: private document", Source: "builtin", Revision: 1}, nil
}

func (wailsSkillStub) AssembleTextSystem(_ context.Context, req skills.StageRequest) (string, error) {
	if req.Profile != skills.WailsRemoteProfile || req.Stage != "storyboard" || req.Phase != "photography" || req.Trace == nil {
		return "", skills.ErrInvalidManual
	}
	req.Trace.Manuals = append(req.Trace.Manuals, skills.SkillManualRef{Path: "library/cinema/_base", Source: "builtin", Revision: 1})
	return "private prompt", nil
}

func TestSkillWorkbenchLibraryAndRehearsal(t *testing.T) {
	gin.SetMode(gin.TestMode)
	router := gin.New()
	registerSkillWorkbenchCatalog(router.Group("/api/v1/admin"), wailsSkillStub{}, wailsSkillStub{})
	request := func(method, path, body string) *httptest.ResponseRecorder {
		rec := httptest.NewRecorder()
		router.ServeHTTP(rec, httptest.NewRequest(method, "/api/v1/admin"+path, strings.NewReader(body)))
		return rec
	}
	list := request(http.MethodGet, "/skill-library", "")
	if list.Code != http.StatusOK || !strings.Contains(list.Body.String(), standaloneSkillPath) || strings.Contains(list.Body.String(), `"body"`) {
		t.Errorf("library should include metadata for standalone documents: %d %s", list.Code, list.Body)
	}
	detail := request(http.MethodGet, "/skill-library?path="+standaloneSkillPath, "")
	if detail.Code != http.StatusOK || !strings.Contains(detail.Body.String(), `"body":"reference: private document"`) || detail.Header().Get("Cache-Control") != "no-store" {
		t.Errorf("library detail should retain private source text: %d %s", detail.Code, detail.Body)
	}
	rehearsal := request(http.MethodPost, "/skill-rehearsal", `{"stage":"storyboard","phase":"photography"}`)
	if rehearsal.Code != http.StatusOK || !strings.Contains(rehearsal.Body.String(), `"path":"library/cinema/_base"`) ||
		!strings.Contains(rehearsal.Body.String(), `"assembled_bytes":14`) || strings.Contains(rehearsal.Body.String(), "private prompt") ||
		rehearsal.Header().Get("Cache-Control") != "no-store" {
		t.Errorf("rehearsal should return metadata without the assembled prompt: %d %s", rehearsal.Code, rehearsal.Body)
	}
}

func (wailsSkillStub) WailsRemoteOptions(_ context.Context, stage, phase, sourceMode, assetKind string) ([]skills.WailsOption, error) {
	switch {
	case stage == "storyboard" && phase == "photography" && sourceMode == "" && assetKind == "", stage == "script" && phase == "" && (sourceMode == "novel" || sourceMode == "") && assetKind == "":
		return []skills.WailsOption{{ID: "story.wuxia", Kind: "story", Label: "武侠"}}, nil
	case stage == "asset_prompt" && phase == "" && sourceMode == "" && assetKind == "scene":
		return []skills.WailsOption{{ID: "art.ink-wash", Kind: "art", Label: "水墨"}}, nil
	default:
		return nil, skills.ErrInvalidManual
	}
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
		{ID: "story.wuxia", Label: "武侠", Suggestion: "江湖叙事", Editable: true},
		{ID: "story.fantasy", Label: "玄幻", Suggestion: "自定义世界"},
	}}}, nil
}

func TestWailsSkillRouteContract(t *testing.T) {
	gin.SetMode(gin.TestMode)
	router := gin.New()
	registerWailsSkillRoutes(router.Group("/api/v1"), wailsSkillStub{}, wailsSkillStub{})
	registerSkillRunRoutes(router.Group("/api/v1/admin"), wailsSkillStub{})
	registerSkillWorkbenchCatalog(router.Group("/api/v1/admin"), wailsSkillStub{}, wailsSkillStub{})
	for _, tc := range []struct {
		path, contains string
		status         int
	}{
		{"/api/v1/skills", `"asset_prompt"`, 200},
		{"/api/v1/skills?stage=storyboard&phase=photography", `"preview_url":"/api/v1/skills?preview=story.wuxia"`, 200},
		{"/api/v1/skills?stage=invalid", `"INVALID_INPUT"`, 422},
		{"/api/v1/skills?preview=story.wuxia", "image sample", 200},
		{"/api/v1/skills?preview=core-contract", `"NOT_FOUND"`, 404},
		{"/api/v1/skills/stages", `"id":"storyboard"`, 200},
		{"/api/v1/skills/options", `"INVALID_INPUT"`, 422},
		{"/api/v1/skills/options?stage=script", `"preview_url":"/api/v1/skills/previews/story.wuxia"`, 200},
		{"/api/v1/skills/options?stage=invalid", `"INVALID_INPUT"`, 422},
		{"/api/v1/skills/options?stage=script&stage=storyboard", `"INVALID_INPUT"`, 422},
		{"/api/v1/skills/previews/story.wuxia", "image sample", 200},
		{"/api/v1/skills/previews/missing", `"NOT_FOUND"`, 404},
		{"/v1/skills", "404", 404},
		{"/api/v1/admin/skill-runs?stage=storyboard&limit=10&offset=20", `"has_more":true`, 200},
		{"/api/v1/admin/skill-runs?stage=storyboard&limit=10&offset=20", `"job_id":"job-id"`, 200},
		{"/api/v1/admin/skill-catalog", `"preview_url":"/api/v1/admin/skill-catalog/previews/story.wuxia"`, 200},
		{"/api/v1/admin/skill-catalog", `"label":"玄幻","suggestion":"自定义世界","stages":null}`, 200},
		{"/api/v1/admin/skill-catalog/story.wuxia", "# private guide", 200},
		{"/api/v1/admin/skill-catalog/unknown", `"NOT_FOUND"`, 404},
		{"/api/v1/admin/skill-catalog/previews/story.wuxia", "image sample", 200},
		{"/api/v1/admin/skill-catalog/previews/custom.1", "uploaded image", 200},
		{"/api/v1/admin/skill-catalog/previews/story.fantasy", `"NOT_FOUND"`, 404},
		{"/api/v1/admin/skill-options?stage=storyboard&phase=photography", `"preview_url":"/api/v1/admin/skill-catalog/previews/story.wuxia"`, 200},
		{"/api/v1/admin/skill-options?stage=script&source_mode=novel", `"id":"story.wuxia"`, 200},
		{"/api/v1/admin/skill-options?stage=asset_prompt&asset_kind=scene", `"id":"art.ink-wash"`, 200},
		{"/api/v1/admin/skill-options", `"INVALID_INPUT"`, 422},
		{"/api/v1/admin/skill-options?stage=invalid", `"INVALID_INPUT"`, 422},
		{"/api/v1/admin/skill-options?stage=script&stage=storyboard&source_mode=novel", `"INVALID_INPUT"`, 422},
		{"/api/v1/admin/skill-options?stage=script&source_mode=novel&preview=story.wuxia", `"INVALID_INPUT"`, 422},
	} {
		rec := httptest.NewRecorder()
		router.ServeHTTP(rec, httptest.NewRequest("GET", tc.path, nil))
		if rec.Code != tc.status || !strings.Contains(rec.Body.String(), tc.contains) ||
			strings.Contains(rec.Body.String(), `"body":`) || strings.Contains(rec.Body.String(), `"editable":true`) {
			t.Errorf("%s: %d %s", tc.path, rec.Code, rec.Body.String())
		}
		if tc.contains == "image sample" && (rec.Header().Get("Content-Type") != "image/png" || rec.Header().Get("X-Content-Type-Options") != "nosniff") {
			t.Errorf("unexpected image headers %v", rec.Header())
		}
	}
}

func TestWailsSkillAuthenticationAndRouteBoundaries(t *testing.T) {
	logger := slog.New(slog.NewTextHandler(io.Discard, nil))
	store := skills.NewManualStore(&pgxpool.Pool{}) // No queries: retained endpoints reject unauthenticated requests.
	router := NewBusinessRouter(logger, func(context.Context) error { return nil }, &auth.Service{}, BusinessServices{
		Manuals: &store, Keys: &apikey.Service{}, Generation: &generation.Service{},
	})
	for _, tc := range []struct {
		method, path string
		status       int
	}{
		{"GET", "/api/v1/skills/stages", 401}, {"GET", "/v1/skills/stages", 404},
		{"GET", "/api/v1/skills/options?stage=script", 401},
		{"GET", "/api/v1/skills/previews/story.wuxia", 401}, {"GET", "/api/v1/admin/skill-runs", 401},
		{"GET", "/api/v1/admin/skill-catalog", 401}, {"GET", "/api/v1/admin/skill-catalog/previews/story.wuxia", 401},
		{"GET", "/api/v1/admin/skill-catalog/story.wuxia", 401},
		{"GET", "/api/v1/admin/skill-options?stage=storyboard&phase=photography", 401},
		{"GET", "/api/v1/admin/skill-library", 401}, {"POST", "/api/v1/admin/skill-rehearsal", 401},
		{"POST", "/api/v1/admin/skill-catalog", 404},
		{"DELETE", "/api/v1/admin/skill-catalog/story.wuxia", 404},
		{"PATCH", "/api/v1/admin/skill-catalog/story.wuxia", 404},
		{"PUT", "/api/v1/admin/skill-catalog/story.wuxia/manual", 404},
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
