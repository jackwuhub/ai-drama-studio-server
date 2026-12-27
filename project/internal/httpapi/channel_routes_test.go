package httpapi

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"ai-drama-studio-server/internal/aicostcatalog"
	"ai-drama-studio-server/internal/auth"
	"github.com/gin-gonic/gin"
)

const (
	channelsPath   = "/api/v1/admin/upstream/channels"
	candidatesPath = channelsPath + "/aicost/candidates"
)

type aicostReaderFunc func(context.Context) (aicostcatalog.Snapshot, error)

func (f aicostReaderFunc) Latest(ctx context.Context) (aicostcatalog.Snapshot, error) { return f(ctx) }

func testChannelEndpoints(xiaoxiao bool, aicost aicostSnapshotReader) *gin.Engine {
	router := gin.New()
	registerChannelEndpoints(router.Group(channelsPath), xiaoxiao, aicost)
	return router
}

func requestChannel(router http.Handler, method, path string) *httptest.ResponseRecorder {
	rec := httptest.NewRecorder()
	router.ServeHTTP(rec, httptest.NewRequest(method, path, nil))
	return rec
}

func TestAICostCandidateRouteIsOperatorOnlyAndReadOnly(t *testing.T) {
	reader := aicostReaderFunc(func(context.Context) (aicostcatalog.Snapshot, error) {
		t.Fatal("an unauthenticated request reached the snapshot store")
		return aicostcatalog.Snapshot{}, nil
	})
	router := NewBusinessRouter(slog.New(slog.NewTextHandler(io.Discard, nil)), nil, &auth.Service{}, BusinessServices{AICostCandidates: reader})
	for _, path := range []string{channelsPath, candidatesPath} {
		rec := requestChannel(router, http.MethodGet, path)
		if rec.Code != http.StatusUnauthorized || rec.Header().Get("Cache-Control") != "no-store" {
			t.Errorf("GET %s: got %d with headers %v", path, rec.Code, rec.Header())
		}
	}
	for _, method := range []string{http.MethodPost, http.MethodPut, http.MethodPatch, http.MethodDelete} {
		if rec := requestChannel(router, method, candidatesPath); rec.Code != http.StatusNotFound {
			t.Errorf("%s candidate path unexpectedly registered: %d", method, rec.Code)
		}
	}
}

func TestAICostCandidateRouteReadsTheConfiguredSnapshotOnly(t *testing.T) {
	snapshot := aicostcatalog.Snapshot{}
	reads := 0
	reader := aicostReaderFunc(func(ctx context.Context) (aicostcatalog.Snapshot, error) {
		reads++
		if _, ok := ctx.Deadline(); !ok {
			t.Fatal("snapshot lookup must be bounded")
		}
		return snapshot, nil
	})
	router := testChannelEndpoints(true, reader)
	channels := requestChannel(router, http.MethodGet, channelsPath)
	if channels.Code != http.StatusOK || !strings.Contains(channels.Body.String(), `{"id":"aicost","name":"AICost","adapter":"aicost","credential_scope":"channel:aicost","configured":true}`) || reads != 0 {
		t.Fatalf("unexpected channel summary: %d %s", channels.Code, channels.Body)
	}

	assertPayload := func(status string, observed string, count int) {
		t.Helper()
		rec := requestChannel(router, http.MethodGet, candidatesPath+"?credential_ref=client-override&exit=xiaoxiao")
		var payload struct {
			Scope       string                    `json:"source_scope"`
			Publishable *bool                     `json:"publishable"`
			Status      string                    `json:"snapshot_status"`
			Observed    string                    `json:"observed_at"`
			Candidates  []aicostcatalog.Candidate `json:"candidates"`
		}
		if rec.Code != http.StatusOK || json.Unmarshal(rec.Body.Bytes(), &payload) != nil ||
			payload.Scope != aicostScope || payload.Publishable == nil || *payload.Publishable ||
			payload.Status != status || payload.Observed != observed || payload.Candidates == nil || len(payload.Candidates) != count ||
			strings.Contains(rec.Body.String(), "credential_ref") || strings.Contains(rec.Body.String(), "client-override") ||
			observed == "" && strings.Contains(rec.Body.String(), "observed_at") {
			t.Fatalf("unexpected snapshot response: %d %s", rec.Code, rec.Body)
		}
		if count > 0 && (payload.Candidates[0].ModelID != "gpt-image-2" || payload.Candidates[0].Kind != aicostcatalog.KindImage) {
			t.Fatalf("wrong classified metadata: %+v", payload.Candidates)
		}
	}
	assertPayload("pending", "", 0)
	snapshot.ObservedAt = time.Date(2026, 12, 27, 16, 0, 0, 0, time.FixedZone("test", 8*60*60))
	assertPayload("ready", "2026-12-27T08:00:00Z", 0)
	snapshot.Candidates = []aicostcatalog.Candidate{{ModelID: "gpt-image-2", Kind: aicostcatalog.KindImage}}
	assertPayload("ready", "2026-12-27T08:00:00Z", 1)
	if reads != 3 {
		t.Fatalf("expected one snapshot read per candidate GET; got %d", reads)
	}
}

func TestAICostCandidateRouteUnconfiguredAndDatabaseFailure(t *testing.T) {
	router := testChannelEndpoints(false, nil)
	if rec := requestChannel(router, http.MethodGet, channelsPath); rec.Code != http.StatusOK ||
		rec.Body.String() != `{"items":[{"id":"xiaoxiao","name":"笑笑","adapter":"xiaoxiao","credential_scope":"channel:xiaoxiao","configured":false},{"id":"aicost","name":"AICost","adapter":"aicost","credential_scope":"channel:aicost","configured":false}]}` {
		t.Fatalf("unexpected unconfigured channel summary: %d %s", rec.Code, rec.Body)
	}
	if rec := requestChannel(router, http.MethodGet, candidatesPath); rec.Code != http.StatusServiceUnavailable ||
		!strings.Contains(rec.Body.String(), `"AICOST_NOT_CONFIGURED"`) {
		t.Fatalf("unexpected unconfigured response: %d %s", rec.Code, rec.Body)
	}
	reader := aicostReaderFunc(func(context.Context) (aicostcatalog.Snapshot, error) {
		return aicostcatalog.Snapshot{}, errors.New("private-database-detail")
	})
	if rec := requestChannel(testChannelEndpoints(false, reader), http.MethodGet, candidatesPath); rec.Code != http.StatusServiceUnavailable ||
		!strings.Contains(rec.Body.String(), `"AICOST_CATALOG_UNAVAILABLE"`) || strings.Contains(rec.Body.String(), "private-database-detail") {
		t.Fatalf("unexpected database error response: %d %s", rec.Code, rec.Body)
	}
}
