package httpapi

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"

	"ai-drama-studio-server/internal/auth"
	"ai-drama-studio-server/internal/jobs"
	"ai-drama-studio-server/internal/xiaoxiao"
	"github.com/gin-gonic/gin"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

const costFixtureID = "90000000-0000-4000-8000-000000000001"

type costFixtureTransport func(*http.Request) (*http.Response, error)

func (f costFixtureTransport) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

type costFixtureReader struct {
	t      *testing.T
	calls  int
	target jobs.XiaoxiaoCostTarget
	err    error
}

func (f *costFixtureReader) Query(context.Context, string, ...any) (pgx.Rows, error) {
	f.t.Fatal("unexpected DB query")
	return nil, nil
}
func (f *costFixtureReader) QueryRow(_ context.Context, q string, args ...any) pgx.Row {
	f.calls++
	if !strings.HasPrefix(q, "SELECT") || len(args) != 2 || args[0] != costFixtureID || args[1] != "channel:xiaoxiao" {
		f.t.Fatal("lookup did not bind the stored job and provider scope")
	}
	return f
}
func (f *costFixtureReader) Scan(dest ...any) error {
	if f.err != nil {
		return f.err
	}
	*dest[0].(*bool), *dest[1].(*bool) = f.target.Xiaoxiao, f.target.Conflict
	*dest[2].(*string), *dest[3].(*string), *dest[4].(*string) = f.target.RequestID, f.target.TaskID, f.target.ModelID
	return nil
}

func costWire(page, pageSize, total int, rows string) string {
	return fmt.Sprintf(`{"success":true,"data":{"page":%d,"page_size":%d,"total":%d,"items":[%s]}}`, page, pageSize, total, rows)
}

func costFixturePanel(t *testing.T, path string, calls *int, responses []string) *xiaoxiao.PanelClient {
	t.Helper()
	c, err := xiaoxiao.NewPanelClient("panel-fixture-token", func(http.RoundTripper) http.RoundTripper {
		return costFixtureTransport(func(req *http.Request) (*http.Response, error) {
			*calls++
			if req.Method != http.MethodGet || req.URL.Scheme+"://"+req.URL.Host != xiaoxiao.PanelOrigin || req.URL.Path != path ||
				req.URL.RawQuery != "p="+strconv.Itoa(*calls)+"&page_size=100" || req.Header.Get("Authorization") != "Bearer panel-fixture-token" {
				t.Fatal("unexpected panel request")
			}
			if *calls > len(responses) {
				t.Fatal("exceeded expected calls")
			}
			body := responses[*calls-1]
			if body == "" {
				return nil, errors.New("private URL and credentials fixture")
			}
			return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(body)), Header: make(http.Header)}, nil
		})
	})
	if err != nil {
		t.Fatal(err)
	}
	return c
}

func TestXiaoxiaoCostMatchesOnlyExactBoundedEvidence(t *testing.T) {
	const exact = `{"id":10,"request_id":"request_1","model_name":"exact-model","type":2,"quota":9223372036854775807,"prompt":"private prompt","account":"private acct","url":"private url","key":"private key"}`
	const similar = `{"id":11,"request_id":"request_11","model_name":"exact-model","type":2,"quota":10}`
	const wrongModel = `{"id":11,"request_id":"request_1","model_name":"Exact-model","type":2,"quota":10}`
	const refund = `{"id":12,"request_id":"request_1","model_name":"exact-model","type":6,"quota":-7}`
	const task = `{"task_id":"task_1","status":"FAILED","quota":0,"data":"private prompt"}`
	logTarget := jobs.XiaoxiaoCostTarget{Xiaoxiao: true, RequestID: "request_1", ModelID: "exact-model"}
	taskTarget := logTarget
	taskTarget.TaskID = "task_1"
	long := []string{}
	for i := 1; i <= xiaoxiaoCostPages; i++ {
		long = append(long, costWire(i, 1, xiaoxiaoCostPages+1, exact))
		if i != 1 {
			long[i-1] = costWire(i, 1, xiaoxiaoCostPages+1, strings.Replace(similar, `"id":11`, fmt.Sprintf(`"id":%d`, i), 1))
		}
	}
	for _, tc := range []struct {
		name, path string
		target     jobs.XiaoxiaoCostTarget
		responses  []string
		want       xiaoxiaoCostEvidence
	}{
		{"exact on later page", "/api/log/self", logTarget, []string{costWire(1, 1, 2, similar), costWire(2, 1, 2, exact)}, xiaoxiaoCostEvidence{Status: "observed", Source: "log", QuotaRaw: "9223372036854775807"}},
		{"similar is not exact", "/api/log/self", logTarget, []string{costWire(1, 1, 1, similar)}, unknownXiaoxiaoCost("not_found")},
		{"case sensitive model", "/api/log/self", logTarget, []string{costWire(1, 1, 1, wrongModel)}, unknownXiaoxiaoCost("conflict")},
		{"refund not netted", "/api/log/self", logTarget, []string{costWire(1, 1, 2, exact), costWire(2, 1, 2, refund)}, unknownXiaoxiaoCost("conflict")},
		{"duplicate rows not inferred", "/api/log/self", logTarget, []string{costWire(1, 1, 2, exact), costWire(2, 1, 2, exact)}, unknownXiaoxiaoCost("conflict")},
		{"quota missing", "/api/log/self", logTarget, []string{costWire(1, 1, 1, strings.Replace(exact, `,"quota":9223372036854775807`, "", 1))}, unknownXiaoxiaoCost("quota_unavailable")},
		{"bounded scan with earlier match", "/api/log/self", logTarget, long, unknownXiaoxiaoCost("incomplete_scan")},
		{"unstable pagination", "/api/log/self", logTarget, []string{costWire(1, 1, 2, exact), costWire(2, 1, 3, similar)}, unknownXiaoxiaoCost("incomplete_scan")},
		{"short page", "/api/log/self", logTarget, []string{costWire(1, 2, 2, exact)}, unknownXiaoxiaoCost("incomplete_scan")},
		{"transport error after match", "/api/log/self", logTarget, []string{costWire(1, 1, 2, exact), ""}, unknownXiaoxiaoCost("panel_unavailable")},
		{"task raw zero is still evidence", "/api/task/self", taskTarget, []string{costWire(1, 1, 1, task)}, xiaoxiaoCostEvidence{Status: "observed", Source: "task", QuotaRaw: "0"}},
		{"task conflict never falls back", "/api/task/self", taskTarget, []string{costWire(1, 2, 2, task+","+task)}, unknownXiaoxiaoCost("conflict")},
		{"task absent never falls back", "/api/task/self", taskTarget, []string{costWire(1, 1, 1, strings.Replace(task, "task_1", "task_11", 1))}, unknownXiaoxiaoCost("not_found")},
		{"other provider guarded", "", jobs.XiaoxiaoCostTarget{RequestID: "request_1", ModelID: "exact-model"}, nil, unknownXiaoxiaoCost("not_xiaoxiao")},
		{"ambiguous stored identity", "", jobs.XiaoxiaoCostTarget{Xiaoxiao: true, Conflict: true}, nil, unknownXiaoxiaoCost("conflict")},
		{"missing frozen model", "", jobs.XiaoxiaoCostTarget{Xiaoxiao: true, RequestID: "request_1"}, nil, unknownXiaoxiaoCost("missing_identity")},
	} {
		t.Run(tc.name, func(t *testing.T) {
			calls := 0
			panel := costFixturePanel(t, tc.path, &calls, tc.responses)
			if got := lookupXiaoxiaoCost(t.Context(), panel, tc.target); got != tc.want || calls != len(tc.responses) {
				t.Fatalf("got %+v (%d calls), want %+v (%d calls)", got, calls, tc.want, len(tc.responses))
			}
		})
	}
}

func TestXiaoxiaoCostRouteExposureAndResponseProjection(t *testing.T) {
	const path = "/api/v1/admin/generations/" + costFixtureID + "/xiaoxiao-cost"
	reader := &costFixtureReader{t: t, target: jobs.XiaoxiaoCostTarget{Xiaoxiao: true, TaskID: "task_1"}}
	svc := jobs.NewWithQueryer(&pgxpool.Pool{}, reader)
	request := func(r http.Handler, method, path string) *httptest.ResponseRecorder {
		w := httptest.NewRecorder()
		r.ServeHTTP(w, httptest.NewRequest(method, path, nil))
		return w
	}
	// Production registration must keep user and unauthenticated callers out.
	production := NewBusinessRouter(slog.Default(), nil, &auth.Service{}, BusinessServices{Jobs: svc})
	if got := request(production, http.MethodGet, path); got.Code != 401 || reader.calls != 0 {
		t.Fatalf("admin route not protected: %d (%d queries)", got.Code, reader.calls)
	}
	if got := request(production, http.MethodGet, strings.Replace(path, "/admin", "", 1)); got.Code != 404 || reader.calls != 0 {
		t.Fatalf("user route unexpectedly mounted: %d (%d queries)", got.Code, reader.calls)
	}
	newOperator := func(domain auth.Domain, panel *xiaoxiao.PanelClient) *gin.Engine {
		r := gin.New()
		admin := r.Group("/api/v1/admin", func(c *gin.Context) {
			c.Set(principalKey, auth.Principal{ID: costFixtureID, Domain: domain})
		})
		registerXiaoxiaoCostRoute(admin, svc, panel)
		return r
	}
	if got := request(newOperator(auth.User, nil), http.MethodGet, path); got.Code != 401 || reader.calls != 0 {
		t.Fatalf("accepted user identity: %d (%d queries)", got.Code, reader.calls)
	}
	calls := 0
	panel := costFixturePanel(t, "/api/task/self", &calls, []string{costWire(1, 100, 1, `{"task_id":"task_1","status":"SUCCESS","quota":4,"prompt":"private prompt","account":"private account","url":"private url","key":"private key"}`)})
	operator := newOperator(auth.Operator, panel)
	if got := request(operator, http.MethodGet, path+"?task_id=client-choice"); got.Code != 422 || reader.calls != 0 || calls != 0 {
		t.Fatalf("accepted client-chosen filter: %d", got.Code)
	}
	if got := request(operator, http.MethodPost, path); got.Code != 404 || reader.calls != 0 || calls != 0 {
		t.Fatalf("accepted mutating method: %d", got.Code)
	}
	if got := request(operator, http.MethodGet, strings.Replace(path, costFixtureID, "invalid", 1)); got.Code != 422 || reader.calls != 0 || calls != 0 {
		t.Fatalf("accepted invalid job ID: %d", got.Code)
	}
	w := request(operator, http.MethodGet, path)
	var got map[string]string
	if err := json.Unmarshal(w.Body.Bytes(), &got); err != nil || w.Code != 200 || w.Header().Get("Cache-Control") != "no-store" || reader.calls != 1 || calls != 1 ||
		len(got) != 3 || got["status"] != "observed" || got["source"] != "task" || got["quota_raw"] != "4" {
		t.Fatalf("unexpected response projection: %d %s", w.Code, w.Body.String())
	}
	if got := request(newOperator(auth.Operator, nil), http.MethodGet, path); got.Code != 200 || !strings.Contains(got.Body.String(), `"reason":"panel_unconfigured"`) {
		t.Fatalf("missing optional panel did not fail closed: %d %s", got.Code, got.Body.String())
	}
	reader.err = pgx.ErrNoRows
	if got := request(operator, http.MethodGet, path); got.Code != 404 || calls != 1 {
		t.Fatalf("missing local job queried upstream: %d", got.Code)
	}
}
