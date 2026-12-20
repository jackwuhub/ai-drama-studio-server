package httpapi

import (
	"encoding/json"
	"io"
	"net/http"
	"strings"
	"testing"
	"time"

	"ai-drama-studio-server/internal/models"
)

type metricsDo func(*http.Request) (*http.Response, error)

func (f metricsDo) Do(r *http.Request) (*http.Response, error) { return f(r) }

func TestPublicCatalogMetricsUsesExactIDAndPreservesZero(t *testing.T) {
	m := &PublicModelMetrics{}
	load := func(json string) error {
		return m.refresh(t.Context(), metricsDo(func(r *http.Request) (*http.Response, error) {
			if r.Method != http.MethodGet || r.URL.String() != modelMetricsURL || len(r.Header) != 0 {
				t.Fatalf("unexpected public-only metrics request: %s %s", r.Method, r.URL)
			}
			return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(json))}, nil
		}))
	}
	err := load(`{"success":true,"data":{"window_minutes":1440,"models":[{"model_name":"real","success_rate_available":true,"success_rate":0,"secret_channel":"private"},{"model_name":"unknown","success_rate_available":false,"success_rate":0},{"model_name":"bad","success_rate_available":true,"success_rate":120}]}}`)
	if err != nil {
		t.Fatal(err)
	}
	item := models.PublicModel{ID: "mdl-platform", Name: "Public Model", MetricsModelID: "real"}
	public, _ := json.Marshal(m.project(item))
	if !strings.Contains(string(public), `"id":"mdl-platform"`) || !strings.Contains(string(public), `"connectivity_rate":0`) || !strings.Contains(string(public), `"connectivity_window_minutes":1440`) || strings.Contains(string(public), "private") || strings.Contains(string(public), `"real"`) {
		t.Fatalf("bad platform projection: %s", public)
	}
	for _, id := range []string{"unknown", "bad", "real-alias"} {
		if m.project(models.PublicModel{ID: "real", MetricsModelID: id}).ConnectivityRate != nil {
			t.Fatalf("invented measurement for %s", id)
		}
	}
	if m.project(models.PublicModel{ID: "real"}).ConnectivityRate != nil {
		t.Fatal("public ID must not substitute for a missing source binding")
	}
	if err := load(`{"success":false}`); err == nil || m.project(item).ConnectivityRate == nil {
		t.Fatal("failed refresh removed a still fresh observation")
	}
	m.updated = time.Now().Add(-11 * time.Minute)
	if m.project(item).ConnectivityRate != nil {
		t.Fatal("stale rate exposed as current")
	}
}
