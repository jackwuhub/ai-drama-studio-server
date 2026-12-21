package httpapi

import (
	"encoding/json"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"ai-drama-studio-server/internal/auth"
	"github.com/gin-gonic/gin"
)

func TestAIPressureWindowKeepsSpikesAndExpiresSamples(t *testing.T) {
	start := time.Unix(1_000_000, 0)
	s := newAIPressure(start)
	for i := 0; i < 5; i++ {
		s.begin(i%3, start)
	}
	busy := s.snapshot(start)
	if len(busy.Trend) != 1 || busy.Peak != 5 || busy.Active != (pressureActive{2, 2, 1, 5}) || busy.P95MS != nil || busy.TimeoutRate != nil {
		t.Fatalf("unexpected active snapshot: %+v", busy)
	}
	for i := 0; i < 5; i++ {
		s.end(i%3, start, start.Add(100*time.Millisecond), i == 0)
	}
	done := s.snapshot(start.Add(6 * time.Second))
	if len(done.Trend) != 2 || done.Trend[0].Active != 5 || done.Trend[1].Active != 0 || done.Active.Total != 0 || done.Requests != 5 || *done.P95MS != 100 || *done.TimeoutRate != .2 {
		t.Fatalf("unexpected recent snapshot: %+v", done)
	}
	expired := s.snapshot(start.Add(5 * time.Minute))
	if len(expired.Trend) != pressureSlots || expired.Peak != 0 || expired.Requests != 0 || expired.P95MS != nil || expired.TimeoutRate != nil {
		t.Fatalf("unexpected expired snapshot: %+v", expired)
	}
}

func TestAIPressureTracksUntilHandlerReturns(t *testing.T) {
	s := newAIPressure(time.Now())
	r := gin.New()
	r.Use(s.middleware)
	registerAIPressureRoute(r.Group("/api/v1/admin"), s)
	r.POST("/fixture", func(c *gin.Context) {
		defer trackAIRequest(c, "video_generation")()
		if s.snapshot(time.Now()).Active.Video != 1 {
			t.Error("ongoing video request not counted")
		}
		c.Status(http.StatusGatewayTimeout)
	})
	r.ServeHTTP(httptest.NewRecorder(), httptest.NewRequest(http.MethodPost, "/fixture", nil))
	w := httptest.NewRecorder()
	r.ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/api/v1/admin/overview/ai-pressure", nil))
	var got pressureSnapshot
	if err := json.Unmarshal(w.Body.Bytes(), &got); err != nil || w.Code != 200 || w.Header().Get("Cache-Control") != "no-store" || got.Active.Total != 0 || got.Requests != 1 || got.TimeoutRate == nil || *got.TimeoutRate != 1 {
		t.Fatalf("unexpected pressure response: %d %s", w.Code, w.Body.String())
	}
}

func TestAIPressureRequiresOperatorAuthentication(t *testing.T) {
	r := NewBusinessRouter(slog.Default(), nil, &auth.Service{}, BusinessServices{})
	w := httptest.NewRecorder()
	r.ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/api/v1/admin/overview/ai-pressure", nil))
	if w.Code != http.StatusUnauthorized {
		t.Fatalf("unexpected status: %d", w.Code)
	}
}
