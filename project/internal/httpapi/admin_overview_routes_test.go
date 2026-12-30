package httpapi

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"ai-drama-studio-server/internal/auth"
	"ai-drama-studio-server/internal/opsruntime"
	"ai-drama-studio-server/internal/opsstats"
	"ai-drama-studio-server/internal/workermetrics"
	"github.com/gin-gonic/gin"
)

type overviewReaderFunc func(context.Context, int) (opsstats.Report, error)

func (f overviewReaderFunc) Read(ctx context.Context, days int) (opsstats.Report, error) {
	return f(ctx, days)
}

func (f overviewReaderFunc) ReadHistory(ctx context.Context, days int) (opsstats.Report, error) {
	return f(ctx, days)
}

type runtimeFixture struct{ got string }

type workerControllerFixture struct{ run, restart string }

func (f *workerControllerFixture) TriggerReconciliation(key string) bool { f.run = key; return true }
func (f *workerControllerFixture) RestartReconciliation(key string) bool {
	f.restart = key
	return true
}

func (*runtimeFixture) Timing(context.Context) (opsruntime.QueueTiming, error) {
	return opsruntime.QueueTiming{SubmitSamples: 8}, nil
}

func (*runtimeFixture) Stability(context.Context, time.Time) (opsruntime.ModelStability, error) {
	return opsruntime.ModelStability{Finished: 3}, nil
}

func (f *runtimeFixture) Recent(_ context.Context, status string) ([]opsruntime.RecentTask, error) {
	f.got = status
	return []opsruntime.RecentTask{{ID: "task", Status: status, Settlement: "pending"}}, nil
}

func TestRecentOpsTasksFilterAndRuntime(t *testing.T) {
	gin.SetMode(gin.TestMode)
	protected := gin.New()
	RegisterUserAdminDomainRoutes(protected, &auth.Service{}, BusinessServices{})
	req := func(r *gin.Engine, path string) *httptest.ResponseRecorder {
		w := httptest.NewRecorder()
		r.ServeHTTP(w, httptest.NewRequest("GET", "/api/v1/admin/overview"+path, nil))
		return w
	}
	if w := req(protected, "/recent-tasks"); w.Code != 401 {
		t.Fatalf("unprotected recent endpoint: %v", w.Code)
	}
	router := gin.New()
	live := &runtimeFixture{}
	registerOverviewRoutes(router.Group("/api/v1/admin"), nil, nil, live, nil, nil)
	if w := req(router, "/recent-tasks?status=failed&status=all"); w.Code != 400 || live.got != "" {
		t.Fatalf("unexpected bad filter result: %v / %s", w.Code, live.got)
	}
	if w := req(router, "/recent-tasks?status=settlement_pending"); w.Code != 200 || live.got != "settlement_pending" || !strings.Contains(w.Body.String(), `"settlement_status":"pending"`) {
		t.Fatalf("recent tasks not projected: %v %s", w.Code, w.Body)
	}
	if w := req(router, ""); !strings.Contains(w.Body.String(), `"submit_samples":8`) || !strings.Contains(w.Body.String(), `"kind":"reconciliation"`) {
		t.Fatalf("runtime missing without history: %s", w.Body)
	}
}
func (overviewReaderFunc) ReadQueue(context.Context) (opsstats.Queue, error) {
	return opsstats.Queue{Running: 4}, nil
}

func (overviewReaderFunc) LiveQueueOnDemand(context.Context) opsstats.QueueSnapshot {
	stamp := time.Now()
	return opsstats.QueueSnapshot{Queue: &opsstats.Queue{Running: 4}, SampledAt: &stamp}
}

func TestAdminOverviewLiveAndHistoryAreIndependent(t *testing.T) {
	gin.SetMode(gin.TestMode)
	protected := gin.New()
	RegisterUserAdminDomainRoutes(protected, &auth.Service{}, BusinessServices{})
	router := gin.New()
	historyReads := 0
	registerOverviewRoutes(router.Group("/api/v1/admin"), overviewReaderFunc(func(_ context.Context, days int) (opsstats.Report, error) {
		historyReads++
		return opsstats.Report{Days: days}, nil
	}), nil, nil, nil, nil)
	request := func(r *gin.Engine, path string) *httptest.ResponseRecorder {
		w := httptest.NewRecorder()
		r.ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/api/v1/admin/overview"+path, nil))
		return w
	}
	for _, path := range []string{"/live", "/history?days=30"} {
		if w := request(protected, path); w.Code != 401 {
			t.Fatalf("operator auth not enforced on %s: %d", path, w.Code)
		}
	}
	if w := request(router, "/live"); w.Code != 200 || w.Header().Get("Cache-Control") != "no-store" || historyReads != 0 || !strings.Contains(w.Body.String(), `"running":4`) || strings.Contains(w.Body.String(), `"stats"`) {
		t.Fatalf("live response should not read history: %d %s", w.Code, w.Body)
	}
	if w := request(router, "/live"); strings.Contains(w.Body.String(), `"realtime_text_dispatch"`) {
		t.Fatalf("obsolete dispatch metrics included: %s", w.Body)
	}
	if w := request(router, "/history?days=30"); w.Code != 200 || w.Header().Get("Cache-Control") != "no-store" || historyReads != 1 || !strings.Contains(w.Body.String(), `"days":30`) || strings.Contains(w.Body.String(), `"running"`) || strings.Contains(w.Body.String(), `"host"`) {
		t.Fatalf("history response should not contain live data: %d %s", w.Code, w.Body)
	}
	if w := request(router, "/history?days=1&days=30"); w.Code != 400 || historyReads != 1 {
		t.Fatalf("invalid range should not query history: %d %s", w.Code, w.Body)
	}
}

func TestAdminOverviewRequiresOperatorAndScopesFailures(t *testing.T) {
	gin.SetMode(gin.TestMode)
	protected := gin.New()
	RegisterUserAdminDomainRoutes(protected, &auth.Service{}, BusinessServices{})
	request := func(r *gin.Engine, query string) *httptest.ResponseRecorder {
		w := httptest.NewRecorder()
		r.ServeHTTP(w, httptest.NewRequest("GET", "/api/v1/admin/overview"+query, nil))
		return w
	}
	if w := request(protected, ""); w.Code != 401 || w.Header().Get("Cache-Control") != "no-store" {
		t.Fatalf("overview auth not enforced: %d %s", w.Code, w.Body)
	}
	router := gin.New()
	calls := 0
	registerOverviewRoutes(router.Group("/api/v1/admin"), overviewReaderFunc(func(_ context.Context, days int) (opsstats.Report, error) {
		calls++
		if days != 30 {
			t.Fatalf("unexpected range: %d", days)
		}
		return opsstats.Report{}, errors.New("private database details")
	}), nil, nil, nil, nil)
	for _, query := range []string{"?days=0", "?days=-1", "?days=91", "?days=bad", "?days=1&days=2"} {
		if w := request(router, query); w.Code != 400 {
			t.Fatalf("bad range %s accepted: %d", query, w.Code)
		}
	}
	w := request(router, "?days=30")
	body := w.Body.String()
	if w.Code != 200 || calls != 1 || !strings.Contains(body, `"stats_unavailable":true`) || !strings.Contains(body, `"scope":"local_host"`) || !strings.Contains(body, `"running":4`) || strings.Contains(body, "private database") || strings.Contains(body, "cpu_percent") {
		t.Fatalf("bad degraded result: %d %s", w.Code, body)
	}
}

type unavailableLiveQueue struct{ overviewReaderFunc }

type staleLiveQueue struct{ overviewReaderFunc }

func (staleLiveQueue) LiveQueueOnDemand(context.Context) opsstats.QueueSnapshot {
	stamp := time.Date(2026, 12, 24, 12, 0, 0, 0, time.UTC)
	return opsstats.QueueSnapshot{Queue: &opsstats.Queue{Running: 7}, SampledAt: &stamp, Stale: true}
}

func TestOverviewLiveReturnsStaleSnapshotWithOriginalTime(t *testing.T) {
	gin.SetMode(gin.TestMode)
	router := gin.New()
	registerOverviewRoutes(router.Group("/api/v1/admin"), staleLiveQueue{}, nil, nil, nil, nil)
	w := httptest.NewRecorder()
	router.ServeHTTP(w, httptest.NewRequest("GET", "/api/v1/admin/overview/live", nil))
	for _, want := range []string{`"running":7`, `"sampled_at":"2026-12-24T12:00:00Z"`, `"stale":true`} {
		if w.Code != 200 || !strings.Contains(w.Body.String(), want) {
			t.Fatalf("missing %s in %d response", want, w.Code)
		}
	}
}

func (unavailableLiveQueue) ReadQueue(context.Context) (opsstats.Queue, error) {
	return opsstats.Queue{Running: 7}, errors.New("private database details")
}

func (unavailableLiveQueue) LiveQueueOnDemand(context.Context) opsstats.QueueSnapshot {
	return opsstats.QueueSnapshot{Stale: true}
}

func TestOverviewLiveQueueFailureIsNullAndKeepsOtherSamples(t *testing.T) {
	gin.SetMode(gin.TestMode)
	router := gin.New()
	registerOverviewRoutes(router.Group("/api/v1/admin"), unavailableLiveQueue{}, nil, nil, nil, nil)
	w := httptest.NewRecorder()
	router.ServeHTTP(w, httptest.NewRequest("GET", "/api/v1/admin/overview/live", nil))
	got := w.Body.String()
	if w.Code != http.StatusOK || !strings.Contains(got, `"queue":null`) || !strings.Contains(got, `"worker"`) ||
		!strings.Contains(got, `"scope":"local_host"`) || strings.Contains(got, `"running"`) || strings.Contains(got, "private database") {
		t.Fatalf("invalid partial live response: %d %s", w.Code, got)
	}
}

func TestOverviewWorkerLanesExposeLiveLocalCountsAndIndependentErrors(t *testing.T) {
	gin.SetMode(gin.TestMode)
	worker := new(workermetrics.Reconciliation)
	now := time.Now()
	worker.Lane(workermetrics.LaneDispatch).StartTask(now)
	worker.Lane(workermetrics.LaneAudit).RecordError(workermetrics.ErrorLedgerHTTPStatus, now)
	w := httptest.NewRecorder()
	router := gin.New()
	registerOverviewRoutes(router.Group("/api/v1/admin"), nil, nil, nil, worker, nil)
	router.ServeHTTP(w, httptest.NewRequest("GET", "/api/v1/admin/overview/live", nil))
	got := w.Body.String()
	if w.Code != 200 || !strings.Contains(got, `"lanes":[`) || !strings.Contains(got, `"kind":"generation_dispatch","state":"busy"`) ||
		!strings.Contains(got, `"kind":"ledger_audit","state":"not_configured","active":0,"control_available":false,"restarting":false,"last_error":{"code":"ledger_http_status"`) {
		t.Fatalf("worker response: %d %s", w.Code, got)
	}
}

func TestWorkerControlsRequireOperatorAndAcceptIdempotentActions(t *testing.T) {
	gin.SetMode(gin.TestMode)
	worker := new(workermetrics.Reconciliation)
	worker.SetControlState(true, false)
	controller := &workerControllerFixture{}
	protected := gin.New()
	RegisterUserAdminDomainRoutes(protected, &auth.Service{}, BusinessServices{WorkerMetrics: worker, WorkerControl: controller})
	request := func(router *gin.Engine, path, key string) *httptest.ResponseRecorder {
		req := httptest.NewRequest("POST", path, nil)
		if key != "" {
			req.Header.Set("Idempotency-Key", key)
		}
		response := httptest.NewRecorder()
		router.ServeHTTP(response, req)
		return response
	}
	path := "/api/v1/admin/overview/worker/run"
	if response := request(protected, path, "1234567890123456"); response.Code != 401 || controller.run != "" {
		t.Fatalf("unauthenticated worker control: %d %s", response.Code, response.Body)
	}
	router := gin.New()
	registerOverviewRoutes(router.Group("/api/v1/admin"), nil, nil, nil, worker, controller)
	if response := request(router, "/api/v1/admin/overview/worker/run", ""); response.Code != 400 {
		t.Fatalf("missing idempotency key accepted: %d", response.Code)
	}
	if response := request(router, "/api/v1/admin/overview/worker/run", "run-key-12345678"); response.Code != 202 || controller.run != "POST:run-key-12345678:" || !strings.Contains(response.Body.String(), `"status":"accepted"`) {
		t.Fatalf("run not accepted: %d %s key=%q", response.Code, response.Body, controller.run)
	}
	if response := request(router, "/api/v1/admin/overview/worker/restart", "restart-key-123456"); response.Code != 202 || controller.restart != "POST:restart-key-123456:" {
		t.Fatalf("restart not accepted: %d %s key=%q", response.Code, response.Body, controller.restart)
	}
	worker.SetControlState(false, false)
	if response := request(router, "/api/v1/admin/overview/worker/run", "another-key-123456"); response.Code != 503 {
		t.Fatalf("disabled worker accepted control: %d %s", response.Code, response.Body)
	}
}

func TestWorkerControlMethodRejectsUnknownActionPath(t *testing.T) {
	gin.SetMode(gin.TestMode)
	worker := new(workermetrics.Reconciliation)
	worker.SetControlState(true, false)
	controller := &workerControllerFixture{}
	router := gin.New()
	registerOverviewRoutes(router.Group("/api/v1/admin"), nil, nil, nil, worker, controller)
	req := httptest.NewRequest("POST", "/api/v1/admin/overview/worker/stop", nil)
	req.Header.Set("Idempotency-Key", "stop-key-1234567")
	response := httptest.NewRecorder()
	router.ServeHTTP(response, req)
	if response.Code != http.StatusNotFound || controller.run != "" || controller.restart != "" {
		t.Fatalf("unknown worker action accepted: %d %s", response.Code, response.Body)
	}
}
