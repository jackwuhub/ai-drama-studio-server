package httpapi

import (
	"testing"

	"ai-drama-studio-server/internal/apikey"
	"ai-drama-studio-server/internal/jobs"
	"ai-drama-studio-server/internal/models"
	"github.com/gin-gonic/gin"
	"github.com/jackc/pgx/v5/pgxpool"
)

func TestPlatformKeyGenerationRoutesExposeUnifiedReadOnly(t *testing.T) {
	router := gin.New()
	registerKeyGenerationRoutes(router, testWrapperSubmitter{}, apikey.New(nil), models.PublicStore{}, jobs.New(&pgxpool.Pool{}))
	routes := map[string]bool{}
	for _, route := range router.Routes() {
		routes[route.Method+" "+route.Path] = true
	}
	if !routes["GET /v1/generations/:id"] {
		t.Fatal("unified task read missing")
	}
	for _, path := range []string{"POST /v1/generations", "POST /v1/generations/:id/refresh", "GET /v1/generations/:id/url", "GET /v1/images/generations/:id", "GET /v1/videos/:id", "GET /v1/media/:id/url"} {
		if routes[path] {
			t.Errorf("unexpected legacy route %s", path)
		}
	}
}
