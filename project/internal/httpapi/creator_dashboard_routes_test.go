package httpapi

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"

	"ai-drama-studio-server/internal/auth"
	"ai-drama-studio-server/internal/creatorinsights"
	"ai-drama-studio-server/internal/creatorstats"
	"github.com/gin-gonic/gin"
	"github.com/jackc/pgx/v5/pgxpool"
)

const dashboardTestOwner = "00000000-0000-0000-0000-000000000001"

type dashboardSpy struct {
	owner  string
	chart  creatorstats.Query
	detail creatorinsights.DetailQuery
	page   creatorinsights.DetailPage
	err    error
}

func (s *dashboardSpy) Read(_ context.Context, owner string, q creatorstats.Query) (creatorstats.Report, error) {
	s.owner, s.chart = owner, q
	return creatorstats.Report{Window: "7d"}, s.err
}

func (s *dashboardSpy) Details(_ context.Context, owner string, q creatorinsights.DetailQuery) (creatorinsights.DetailPage, error) {
	s.owner, s.detail = owner, q
	if s.page.Items != nil {
		return s.page, s.err
	}
	return creatorinsights.DetailPage{Items: []creatorinsights.Detail{}}, s.err
}

func (s *dashboardSpy) Alerts(_ context.Context, owner string) (creatorinsights.AlertList, error) {
	s.owner = owner
	return creatorinsights.AlertList{Items: []creatorinsights.Alert{{Kind: "settlement_pending", Destination: "task"}}}, s.err
}

func TestCreatorDashboardRequiresSessionAndDisablesCaching(t *testing.T) {
	r := gin.New()
	RegisterCreatorDashboardRoutes(r, &auth.Service{}, creatorstats.New(&pgxpool.Pool{}), creatorinsights.New(&pgxpool.Pool{}))
	for _, suffix := range []string{"", "/details", "/alerts"} {
		for _, token := range []string{"", "Bearer platform-api-key"} {
			w := httptest.NewRecorder()
			req := httptest.NewRequest(http.MethodGet, "/api/v1/me/usage-dashboard"+suffix+"?invalid=1", nil)
			req.Header.Set("Authorization", token)
			r.ServeHTTP(w, req)
			if w.Code != http.StatusUnauthorized || w.Header().Get("Cache-Control") != "no-store" {
				t.Fatalf("%s: got status=%d cache=%s", suffix, w.Code, w.Header().Get("Cache-Control"))
			}
		}
	}
}

func TestCreatorDashboardRouteContract(t *testing.T) {
	r := gin.New()
	g := r.Group("/api/v1/me/usage-dashboard", func(c *gin.Context) {
		c.Set(principalKey, auth.Principal{ID: dashboardTestOwner, Domain: auth.User})
	})
	s := &dashboardSpy{}
	registerCreatorDashboardRoutes(g, s, s)
	get := func(suffix string) *httptest.ResponseRecorder {
		w := httptest.NewRecorder()
		r.ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/api/v1/me/usage-dashboard"+suffix, nil))
		return w
	}
	if w := get("?window=24h&key_id=example"); w.Code != 200 || s.owner != dashboardTestOwner || s.chart.Window != "24h" || s.chart.KeyID != "example" {
		t.Fatalf("chart request: %d %#v", w.Code, s)
	}
	const detail = "/details?start=2026-12-18T08:00:00%2B08:00&end=2026-12-19T08:00:00%2B08:00&kind=points&model_id=m1"
	if w := get(detail); w.Code != 200 || s.owner != dashboardTestOwner || s.detail.Limit != 20 ||
		s.detail.ModelID != "m1" || s.detail.Kind != "points" || s.detail.End.Sub(s.detail.Start) != 24*time.Hour {
		t.Fatalf("detail request: %d %s %#v", w.Code, w.Body.String(), s)
	}
	if w := get("/alerts"); w.Code != 200 || s.owner != dashboardTestOwner || !strings.Contains(w.Body.String(), `"destination":"task"`) {
		t.Fatalf("alert request: %d %s", w.Code, w.Body.String())
	}
	s.owner = ""
	for _, path := range []string{"?window=24h&window=7d", detail + "&limit=0", detail + "&limit=101", detail + "&offset=1", "/alerts?user_id=foreign", "/alerts?q=%XX", "/details?start=bad"} {
		if w := get(path); w.Code != 422 || s.owner != "" {
			t.Fatalf("malformed %s reached service or wrong status: %d, %s", path, w.Code, w.Body.String())
		}
	}
	s.err = creatorinsights.ErrKeyNotFound
	if w := get(detail); w.Code != 404 || !strings.Contains(w.Body.String(), `"code":"NOT_FOUND"`) {
		t.Fatalf("unknown key: %d %s", w.Code, w.Body.String())
	}
}

func TestCreatorDashboardDetailProjectsModelsAndResolvesFilter(t *testing.T) {
	r := gin.New()
	g := r.Group("/api/v1/me/usage-dashboard", func(c *gin.Context) {
		c.Set(principalKey, auth.Principal{ID: dashboardTestOwner, Domain: auth.User})
	})
	catalog := &userModelCatalogSpy{names: map[string]string{userTestInternalModel: userTestCallName}}
	s := &dashboardSpy{page: creatorinsights.DetailPage{NextCursor: "next", Items: []creatorinsights.Detail{
		{ModelID: userTestInternalModel, Model: userTestInternalModel, Points: "4.000000"},
		{ModelID: userTestUnknownModel, Model: userTestUnknownModel, Points: "1.000000"},
	}}}
	registerCreatorDashboardRoutes(g, s, s, catalog)
	get := func(model string) *httptest.ResponseRecorder {
		w := httptest.NewRecorder()
		r.ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/api/v1/me/usage-dashboard/details?start=2026-12-18T00:00:00Z&end=2026-12-19T00:00:00Z&kind=points&model_id="+url.QueryEscape(model), nil))
		return w
	}
	w := get(userTestCallName)
	var result creatorinsights.DetailPage
	if w.Code != 200 || s.detail.ModelID != userTestInternalModel || json.Unmarshal(w.Body.Bytes(), &result) != nil || result.NextCursor != "next" || len(result.Items) != 2 {
		t.Fatalf("unexpected detail response: status=%v body=%s filters=%+v", w.Code, w.Body.String(), s.detail)
	}
	if result.Items[0].ModelID != userTestCallName || result.Items[0].Model != userTestCallName || result.Items[0].Points != "4.000000" || result.Items[1].ModelID != "" || strings.Contains(w.Body.String(), "mdl-") {
		t.Fatalf("bad public model projection: %s", w.Body.String())
	}
	if w := get("historical-model"); w.Code != 200 || s.detail.ModelID != "historical-model" {
		t.Fatalf("unmapped legacy filter changed: %d %v", w.Code, s.detail.ModelID)
	}
	if w := get("bad\x00model"); w.Code != 422 || len(catalog.resolves) != 2 {
		t.Fatalf("invalid model filter reached catalog: %d %v", w.Code, catalog.resolves)
	}
	catalog.err = errors.New("lookup failed")
	if w := get(userTestCallName); w.Code != 500 || strings.Contains(w.Body.String(), catalog.err.Error()) {
		t.Fatalf("expected generic storage error: %d %s", w.Code, w.Body.String())
	}
}
