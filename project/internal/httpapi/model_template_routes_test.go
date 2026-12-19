package httpapi

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"log/slog"
	"net/http/httptest"
	"strings"
	"testing"

	"ai-drama-studio-server/internal/auth"
	"ai-drama-studio-server/internal/modeltemplate"
	"github.com/gin-gonic/gin"
)

type templateStoreStub struct {
	expected int64
	template modeltemplate.Template
	saves    int
}

func (s *templateStoreStub) Read(context.Context, string) (modeltemplate.Draft, error) {
	return modeltemplate.Draft{Version: 2, Status: "draft", Template: s.template}, nil
}
func (s *templateStoreStub) Save(_ context.Context, operator string, expected int64, t modeltemplate.Template) (modeltemplate.Draft, error) {
	s.saves++
	if operator != "operator" || expected != s.expected {
		return modeltemplate.Draft{}, modeltemplate.ErrConflict
	}
	if err := modeltemplate.Validate(t); err != nil {
		return modeltemplate.Draft{}, err
	}
	return modeltemplate.Draft{Version: expected + 1, Status: "draft", Template: t}, nil
}
func TestTemplateRoutesRequireOperatorAndKeepDraftsPrivate(t *testing.T) {
	router := NewBusinessRouter(slog.New(slog.NewTextHandler(io.Discard, nil)), func(context.Context) error { return nil }, &auth.Service{}, BusinessServices{ModelTemplates: modeltemplate.New(nil)})
	for _, item := range []struct {
		method, path string
		status       int
	}{
		{"GET", "/api/v1/admin/model-capability-templates/presets", 401},
		{"GET", "/api/v1/admin/model-capability-templates/test", 401},
		{"PUT", "/api/v1/admin/model-capability-templates/test", 401},
		{"POST", "/api/v1/admin/model-capability-templates/test/validate", 401},
		{"GET", "/api/v1/model-capability-templates/test", 404},
	} {
		rec := httptest.NewRecorder()
		router.ServeHTTP(rec, httptest.NewRequest(item.method, item.path, nil))
		if rec.Code != item.status {
			t.Fatalf("%s: %d %s", item.path, rec.Code, rec.Body.String())
		}
	}
}
func TestTemplatePreviewUsesSharedFileRulesAndRoutes(t *testing.T) {
	gin.SetMode(gin.TestMode)
	r := gin.New()
	g := r.Group("/admin")
	g.Use(func(c *gin.Context) { c.Set(principalKey, auth.Principal{ID: "operator", Domain: auth.Operator}) })
	tmpl := modeltemplate.Template{SchemaVersion: 1, ModelID: "gpt-image-2", Capabilities: []modeltemplate.Capability{modeltemplate.Presets()[1]}}
	store := &templateStoreStub{expected: 2, template: tmpl}
	registerModelTemplateRoutes(g, store)
	v := modeltemplate.Values{Capability: "image_edit", Parameters: map[string]json.RawMessage{"prompt": json.RawMessage(`"scene"`)}}
	post := func(values modeltemplate.Values) *httptest.ResponseRecorder {
		body, _ := json.Marshal(map[string]any{"template": tmpl, "values": values})
		rec := httptest.NewRecorder()
		r.ServeHTTP(rec, httptest.NewRequest("POST", "/admin/model-capability-templates/gpt-image-2/validate", bytes.NewReader(body)))
		return rec
	}
	if rec := post(v); rec.Code != 422 {
		t.Fatalf("missing image accepted: %d %s", rec.Code, rec.Body.String())
	}
	v.Files = []modeltemplate.File{{Field: "images", MIME: "image/png", Bytes: 100}}
	rec := post(v)
	if rec.Code != 200 || !strings.Contains(rec.Body.String(), "/v1/images/edits") || !strings.Contains(rec.Body.String(), `"paid_request_sent":false`) {
		t.Fatalf("%d %s", rec.Code, rec.Body.String())
	}
	if store.saves != 0 {
		t.Fatal("preview mutated draft")
	}
	body, _ := json.Marshal(map[string]any{"expected_version": 2, "template": tmpl})
	rec = httptest.NewRecorder()
	r.ServeHTTP(rec, httptest.NewRequest("PUT", "/admin/model-capability-templates/gpt-image-2", bytes.NewReader(body)))
	if rec.Code != 200 || !strings.Contains(rec.Body.String(), `"version":3`) {
		t.Fatalf("%d %s", rec.Code, rec.Body.String())
	}
	body, _ = json.Marshal(map[string]any{"expected_version": 1, "template": tmpl})
	rec = httptest.NewRecorder()
	r.ServeHTTP(rec, httptest.NewRequest("PUT", "/admin/model-capability-templates/gpt-image-2", bytes.NewReader(body)))
	if rec.Code != 409 {
		t.Fatalf("stale version: %d", rec.Code)
	}
	rec = httptest.NewRecorder()
	r.ServeHTTP(rec, httptest.NewRequest("PUT", "/admin/model-capability-templates/gpt-image-2", strings.NewReader(`{"expected_version":2,"template":{},"upstream_url":"https://example.invalid"}`)))
	if rec.Code != 422 {
		t.Fatalf("unknown wiring field accepted: %d", rec.Code)
	}
}
