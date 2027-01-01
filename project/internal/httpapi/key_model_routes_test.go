package httpapi

import (
	"context"
	"encoding/json"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"ai-drama-studio-server/internal/apikey"
	"ai-drama-studio-server/internal/models"
	"github.com/gin-gonic/gin"
	"github.com/jackc/pgx/v5/pgxpool"
)

func TestKeyModelCatalogRequiresKeyBeforeCatalogRead(t *testing.T) {
	gin.SetMode(gin.TestMode)
	pool, err := pgxpool.New(context.Background(), "postgres://localhost:5432/unused")
	if err != nil {
		t.Fatal(err)
	}
	defer pool.Close()
	router := gin.New()
	RegisterKeyModelRoutes(router, apikey.New(pool), models.NewPublicStore(pool))
	for _, path := range []string{"/v1/models", "/v1/models/private-model"} {
		for _, value := range []string{"", "Bearer user_session", "Bearer ads_sk_fake"} {
			rec := httptest.NewRecorder()
			req := httptest.NewRequest("GET", path, nil)
			req.Header.Set("Authorization", value)
			router.ServeHTTP(rec, req)
			if rec.Code != 401 || rec.Header().Get("Cache-Control") != "no-store" || strings.Contains(rec.Body.String(), "data") {
				t.Fatalf("invalid Key revealed catalog: %d %s", rec.Code, rec.Body.String())
			}
		}
	}
}

func TestKeyModelCatalogProtocolShapesAndPagination(t *testing.T) {
	router := gin.New()
	key := "sk-" + strings.Repeat("A", 43)
	when := time.Date(2026, 12, 18, 12, 0, 0, 0, time.UTC)
	var reads int
	list := func(_ context.Context, secret string) ([]apikey.ModelEntry, error) {
		reads++
		if secret != key {
			t.Fatal("wrong key passed to catalog")
		}
		api := []models.APICapability{{Protocol: "anthropic_messages", Endpoint: "/v1/messages", Mode: "native", Streaming: true}}
		return []apikey.ModelEntry{
			{ID: "a", Name: "Alpha", Object: "model", Created: when.Unix(), OwnedBy: "platform", Published: when, API: api},
			{ID: "image", Object: "model", Capability: "image_generation"},
			{ID: "z", Name: "Omega", Object: "model", Published: when, API: api},
		}, nil
	}
	registerProtocolModelRoutes(router, list, func(ctx context.Context, secret, id string) (apikey.ModelEntry, error) {
		items, err := list(ctx, secret)
		for _, item := range items {
			if item.ID == id {
				return item, err
			}
		}
		if id == "hidden-legacy-alias" && secret == key {
			return apikey.ModelEntry{ID: id, Object: "model"}, nil
		}
		return apikey.ModelEntry{}, apikey.ErrPublicModelNotFound
	})
	check := func(path string, useAnthropic, ambiguous bool, status int, fields ...string) {
		t.Helper()
		req := httptest.NewRequest("GET", path, nil)
		if useAnthropic {
			req.Header.Set("X-API-Key", key)
			req.Header.Set("anthropic-version", "2023-06-01")
		}
		if !useAnthropic || ambiguous {
			req.Header.Set("Authorization", "Bearer "+key)
		}
		rec := httptest.NewRecorder()
		router.ServeHTTP(rec, req)
		body := rec.Body.String()
		if rec.Code != status || !json.Valid(rec.Body.Bytes()) || strings.Contains(body, key) {
			t.Fatalf("%s: %d %s", path, rec.Code, body)
		}
		for _, field := range fields {
			if !strings.Contains(body, field) {
				t.Errorf("%s: missing %s in %s", path, field, body)
			}
		}
	}
	conflict := httptest.NewRequest("GET", "/v1/models", nil)
	conflict.Header.Set("Authorization", "Bearer "+key)
	conflict.Header.Set("X-API-Key", "sk-"+strings.Repeat("B", 43))
	rejected := httptest.NewRecorder()
	router.ServeHTTP(rejected, conflict)
	if rejected.Code != 401 {
		t.Fatalf("different credentials: %d", rejected.Code)
	}
	if reads != 0 {
		t.Fatal("ambiguous credentials were read")
	}
	check("/v1/models", true, true, 200, `"type":"model"`, `"api":`)
	openAI := httptest.NewRequest("GET", "/v1/models", nil)
	openAI.Header.Set("Authorization", "Bearer "+key)
	openAI.Header.Set("X-API-Key", key)
	accepted := httptest.NewRecorder()
	router.ServeHTTP(accepted, openAI)
	if accepted.Code != 200 || !strings.Contains(accepted.Body.String(), `"object":"list"`) {
		t.Fatalf("matching OpenAI credentials: %d %s", accepted.Code, accepted.Body)
	}
	check("/v1/models", false, false, 200, `"object":"list"`, `"owned_by":"platform"`, `"id":"image"`, `"api":`)
	check("/v1/models?limit=1", true, false, 200, `"has_more":true`, `"last_id":"a"`, `"type":"model"`, `"created_at":"2026-12-18T12:00:00Z"`)
	check("/v1/models?after_id=a", true, false, 200, `"has_more":false`, `"first_id":"z"`)
	check("/v1/models?after_id=image", true, false, 400, `"type":"invalid_request_error"`)
	check("/v1/models/image", true, false, 404, `"type":"not_found_error"`)
	check("/v1/models/z", true, false, 200, `"display_name":"Omega"`)
	check("/v1/models/hidden-legacy-alias", false, false, 200, `"id":"hidden-legacy-alias"`)
}
