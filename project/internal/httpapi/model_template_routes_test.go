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
	"ai-drama-studio-server/internal/models"
	"ai-drama-studio-server/internal/modeltemplate"
	"github.com/gin-gonic/gin"
)

type templateStoreStub struct {
	expected int64
	template modeltemplate.Template
	saves    int
}

func (s *templateStoreStub) Read(context.Context, string) (modeltemplate.Draft, error) {
	return modeltemplate.Draft{Version: 2, Status: "draft", ModelType: "image", Template: s.template}, nil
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
		{"GET", "/api/v1/admin/model-capability-templates/test/suggestion?snapshot_id=test", 401},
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
	image := modeltemplate.Presets()[0]
	image.Inputs = []modeltemplate.MediaInput{{Name: "images", Label: "参考图片", MaxCount: 1, MaxBytes: 1024, MIMETypes: []string{"image/png"}}}
	tmpl := modeltemplate.Template{SchemaVersion: 1, ModelID: "gpt-image-2", Capabilities: []modeltemplate.Capability{image}}
	store := &templateStoreStub{expected: 2, template: tmpl}
	registerModelTemplateRoutes(g, store, nil)
	v := modeltemplate.Values{Capability: "image_generation", Parameters: map[string]json.RawMessage{"prompt": json.RawMessage(`"scene"`)}}
	post := func(values modeltemplate.Values) *httptest.ResponseRecorder {
		body, _ := json.Marshal(map[string]any{"template": tmpl, "values": values})
		rec := httptest.NewRecorder()
		r.ServeHTTP(rec, httptest.NewRequest("POST", "/admin/model-capability-templates/gpt-image-2/validate", bytes.NewReader(body)))
		return rec
	}
	if rec := post(v); rec.Code != 200 || !strings.Contains(rec.Body.String(), "/v1/images/generations") {
		t.Fatalf("prompt-only route: %d %s", rec.Code, rec.Body.String())
	}
	v.Files = []modeltemplate.File{{Field: "images", MIME: "image/png", Bytes: 100}}
	rec := post(v)
	if rec.Code != 200 || !strings.Contains(rec.Body.String(), "/v1/images/edits") || !strings.Contains(rec.Body.String(), `"paid_request_sent":false`) {
		t.Fatalf("%d %s", rec.Code, rec.Body.String())
	}
	if store.saves != 0 {
		t.Fatal("preview mutated draft")
	}
	wrong := tmpl
	wrong.Capabilities = []modeltemplate.Capability{modeltemplate.Presets()[1]}
	wrongBody, _ := json.Marshal(map[string]any{"template": wrong, "values": map[string]any{"capability": "video_generation", "parameters": map[string]string{"prompt": "scene"}}})
	wrongRec := httptest.NewRecorder()
	r.ServeHTTP(wrongRec, httptest.NewRequest("POST", "/admin/model-capability-templates/gpt-image-2/validate", bytes.NewReader(wrongBody)))
	if wrongRec.Code != 422 || !strings.Contains(wrongRec.Body.String(), "模型分类不符") {
		t.Fatalf("cross-category preview accepted: %d %s", wrongRec.Code, wrongRec.Body)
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

type catalogReaderFunc func(context.Context, string, string) (json.RawMessage, error)

type liveTemplateStoreStub struct {
	templateStoreStub
	err error
}

func (s *liveTemplateStoreStub) SaveWithStatus(_ context.Context, operator string, version int64, status string, t modeltemplate.Template) (modeltemplate.Draft, error) {
	if operator != "operator" || version != 2 || status != "published" {
		return modeltemplate.Draft{}, modeltemplate.ErrConflict
	}
	if s.err != nil {
		return modeltemplate.Draft{}, s.err
	}
	return modeltemplate.Draft{Version: 3, Status: "published", Template: t}, nil
}

func TestTemplateSavePublishedReturnsActiveStatus(t *testing.T) {
	r := gin.New()
	g := r.Group("/admin", func(c *gin.Context) { c.Set(principalKey, auth.Principal{ID: "operator", Domain: auth.Operator}) })
	store := &liveTemplateStoreStub{}
	registerModelTemplateRoutes(g, store, nil)
	save := func(status string) *httptest.ResponseRecorder {
		payload, _ := json.Marshal(map[string]any{"expected_version": 2, "expected_status": status, "template": map[string]any{"model_id": "test-model"}})
		rec := httptest.NewRecorder()
		r.ServeHTTP(rec, httptest.NewRequest("PUT", "/admin/model-capability-templates/test-model", bytes.NewReader(payload)))
		return rec
	}
	if rec := save("published"); rec.Code != 200 || !strings.Contains(rec.Body.String(), `"status":"published"`) {
		t.Fatalf("live save: %d %s", rec.Code, rec.Body)
	}
	if rec := save("draft"); rec.Code != 409 || !strings.Contains(rec.Body.String(), "TEMPLATE_VERSION_CONFLICT") {
		t.Fatalf("state conflict: %d %s", rec.Code, rec.Body)
	}
	store.err = &models.ActivationBlocker{Reason: "当前平台不支持该字段"}
	if rec := save("published"); rec.Code != 422 || !strings.Contains(rec.Body.String(), "当前平台不支持该字段") {
		t.Fatalf("validation: %d %s", rec.Code, rec.Body)
	}
}

func (f catalogReaderFunc) OperatorPayload(ctx context.Context, operator, id string) (json.RawMessage, error) {
	return f(ctx, operator, id)
}

func TestTemplateCatalogSuggestionUsesRequestedSnapshotWithoutSaving(t *testing.T) {
	const snapshot = "1ea9849a-a19c-4c09-854e-093071314f23"
	store := &templateStoreStub{}
	r := gin.New()
	admin := r.Group("/admin")
	admin.Use(func(c *gin.Context) { c.Set(principalKey, auth.Principal{ID: "operator", Domain: auth.Operator}) })
	var reads int
	registerModelTemplateRoutes(admin, store, catalogReaderFunc(func(_ context.Context, operator, id string) (json.RawMessage, error) {
		reads++
		if operator != "operator" {
			t.Fatalf("lost operator: %s", operator)
		}
		if id != snapshot {
			return nil, models.ErrCatalogNotFound
		}
		return json.RawMessage(`{"success":true,"data":{"catalog_version":"fixture","supported_endpoint":{"openai":{"method":"POST","path":"/v1/chat/completions"}},"models":[{"model_name":"text-model","model_type":"language","supported_endpoint_types":["openai"],"billing_expr":"private-rule"}]}}`), nil
	}))
	get := func(model, query string) *httptest.ResponseRecorder {
		rec := httptest.NewRecorder()
		r.ServeHTTP(rec, httptest.NewRequest("GET", "/admin/model-capability-templates/"+model+"/suggestion"+query, nil))
		return rec
	}
	for _, query := range []string{"", "?snapshot_id=", "?snapshot_id=" + snapshot + "&snapshot_id=" + snapshot} {
		if rec := get("text-model", query); rec.Code != 422 || reads != 0 {
			t.Fatalf("unexpected result %d %s (reads %d)", rec.Code, rec.Body, reads)
		}
	}
	if rec := get("text-model", "?snapshot_id="+snapshot); rec.Code != 200 ||
		!strings.Contains(rec.Body.String(), `"id":"text_chat"`) || !strings.Contains(rec.Body.String(), `"model_type":"text"`) || strings.Contains(rec.Body.String(), "private-rule") {
		t.Fatalf("unexpected suggestion: %d %s", rec.Code, rec.Body)
	}
	if rec := get("Text-model", "?snapshot_id="+snapshot); rec.Code != 200 || !strings.Contains(rec.Body.String(), `"capabilities":[],"bindings":[],"issues":["catalog_model_missing"]`) {
		t.Fatalf("model lookup was not exact: %d %s", rec.Code, rec.Body)
	}
	if rec := get("text-model", "?snapshot_id=missing"); rec.Code != 404 {
		t.Fatalf("unexpected fallback for missing snapshot: %d %s", rec.Code, rec.Body)
	}
	if store.saves != 0 {
		t.Fatal("read-only suggestion mutated stored drafts")
	}
}
