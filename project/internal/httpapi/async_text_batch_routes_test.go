package httpapi

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"ai-drama-studio-server/internal/apikey"
	"ai-drama-studio-server/internal/auth"
	"ai-drama-studio-server/internal/generation"
	"ai-drama-studio-server/internal/jobs"
	"github.com/gin-gonic/gin"
)

const asyncBatchPath = "/v1/text/batches"
const asyncTestTaskID = "11111111-1111-4111-8111-111111111111"
const asyncTestPlainBody = `{"model":"public-model","messages":[{"role":"user","content":"hello"}]}`

func TestAsyncTextSharedQuotaPreservesRealtimeProtocol(t *testing.T) {
	for _, tc := range []struct {
		err         error
		status      int
		retry, code string
	}{
		{fmt.Errorf("transport: %w", &generation.TextQuotaError{RetryAfter: 1200 * time.Millisecond}), http.StatusTooManyRequests, "2", "rate_limit_exceeded"},
		{generation.ErrServiceUnavailable, http.StatusServiceUnavailable, "", "generation_unavailable"},
	} {
		r := protocolTestRouter(t, func(context.Context, generation.SubmitRequest, func([]byte) error) (generation.SubmitResult, error) {
			return generation.SubmitResult{}, tc.err
		})
		w := asyncTestPost(r, "/v1/chat/completions", asyncTestPlainBody)
		if w.Code != tc.status || w.Header().Get("Retry-After") != tc.retry || !strings.Contains(w.Body.String(), tc.code) {
			t.Errorf("unexpected realtime quota response: %d %q %s", w.Code, w.Header().Get("Retry-After"), w.Body)
		}
	}
}

type asyncTestService struct {
	admit    func(generation.SubmitRequest) (generation.AsyncTextAdmission, error)
	statuses func(user, key string, ids []string) ([]generation.AsyncTextTaskStatus, error)
	result   func(user, key, id string) (generation.AsyncTextTaskResult, error)
}

func (s asyncTestService) AdmitAsyncText(_ context.Context, r generation.SubmitRequest) (generation.AsyncTextAdmission, error) {
	return s.admit(r)
}
func (s asyncTestService) AsyncTextTaskStatuses(_ context.Context, user, key string, ids []string) ([]generation.AsyncTextTaskStatus, error) {
	return s.statuses(user, key, ids)
}
func (s asyncTestService) AsyncTextTaskResult(_ context.Context, user, key, id string) (generation.AsyncTextTaskResult, error) {
	return s.result(user, key, id)
}

func asyncTestRouter(enabled bool, svc asyncTestService) *gin.Engine {
	return asyncTestRouterFlags(enabled, enabled, svc)
}

func asyncTestRouterFlags(accept, read bool, svc asyncTestService) *gin.Engine {
	r := gin.New()
	RegisterAsyncTextBatchRoutes(r, accept, read, svc, protocolAuthFunc(func(_ context.Context, key string) (apikey.Key, error) {
		if key != gatewayTestKey {
			return apikey.Key{}, apikey.ErrInactive
		}
		return apikey.Key{ID: "key", UserID: "owner"}, nil
	}))
	return r
}

func TestAsyncTextStopIntakeKeepsExistingResultsReadable(t *testing.T) {
	id := "11111111-1111-4111-8111-000000000001"
	r := asyncTestRouterFlags(false, true, asyncTestService{
		admit: func(generation.SubmitRequest) (generation.AsyncTextAdmission, error) {
			t.Fatal("read-only deployment reached intake")
			return generation.AsyncTextAdmission{}, nil
		},
		statuses: func(user, key string, ids []string) ([]generation.AsyncTextTaskStatus, error) {
			if user != "owner" || key != "key" || len(ids) != 1 || ids[0] != id {
				t.Fatal("incorrect read scope")
			}
			return []generation.AsyncTextTaskStatus{{TaskID: id, Delivered: true}}, nil
		},
	})
	if w := asyncTestPost(r, asyncBatchPath, `{"items":[]}`); w.Code != http.StatusNotFound {
		t.Fatalf("intake status: %d", w.Code)
	}
	if w := asyncTestPost(r, asyncBatchPath+"/status", `{"task_ids":["`+id+`"]}`); w.Code != http.StatusOK || !strings.Contains(w.Body.String(), id) {
		t.Fatalf("status read: %d %s", w.Code, w.Body)
	}
}

func asyncTestPost(r *gin.Engine, path, body string) *httptest.ResponseRecorder {
	w := httptest.NewRecorder()
	r.ServeHTTP(w, protocolTestRequest(path, body))
	return w
}

func TestAsyncTextBatchReceives201AndReturnsScopedReplay(t *testing.T) {
	items := make([]string, 201)
	for i := range items {
		items[i] = fmt.Sprintf(`{"idempotency_key":"k%d","protocol":"chat_completions","body":%s}`, i, asyncTestPlainBody)
	}
	ids := map[string]string{}
	r := asyncTestRouter(true, asyncTestService{admit: func(req generation.SubmitRequest) (generation.AsyncTextAdmission, error) {
		if req.UserID != "owner" || req.KeyID != "key" || req.ModelID != "public-model" || req.TextProtocol != generation.TextOpenAI || req.Capability != "text" || !strings.Contains(string(req.Body), `"stream":false`) {
			t.Fatalf("bad admission request: %+v", req)
		}
		id := ids[req.IdempotencyKey]
		replayed := id != ""
		if id == "" {
			id = fmt.Sprintf("11111111-1111-4111-8111-%012d", len(ids)+1)
			ids[req.IdempotencyKey] = id
		}
		return generation.AsyncTextAdmission{TaskID: id, Replayed: replayed}, nil
	}})
	for i, body := range []string{`{"items":[` + strings.Join(items, ",") + `]}`, `{"items":[` + items[0] + `]}`} {
		w := asyncTestPost(r, asyncBatchPath, body)
		var got struct{ Items []asyncTextItemResponse }
		if w.Code != http.StatusOK || w.Header().Get("Cache-Control") != "no-store" || json.Unmarshal(w.Body.Bytes(), &got) != nil || len(got.Items) != []int{201, 1}[i] || len(ids) != 201 {
			t.Fatalf("wrong batch response: %d %s", w.Code, w.Body)
		}
		for j, row := range got.Items {
			if row.Index != j || row.TaskID != ids[fmt.Sprintf("k%d", j)] || row.Error != nil || row.Replayed != (i == 1) {
				t.Fatalf("wrong item response: %+v", row)
			}
		}
	}
}

func TestAsyncTextBatchPartialErrorsAndUnsupportedFeatures(t *testing.T) {
	calls := 0
	r := asyncTestRouter(true, asyncTestService{admit: func(req generation.SubmitRequest) (generation.AsyncTextAdmission, error) {
		calls++
		switch req.IdempotencyKey {
		case "full":
			return generation.AsyncTextAdmission{}, generation.ErrAsyncQueueFull
		case "conflict":
			return generation.AsyncTextAdmission{}, generation.ErrAsyncQueueConflict
		case "ok":
			return generation.AsyncTextAdmission{TaskID: asyncTestTaskID}, nil
		default:
			t.Fatalf("unsupported item reached admission: %q", req.IdempotencyKey)
			return generation.AsyncTextAdmission{}, nil
		}
	}})
	keys := []string{"ok", "full", "conflict", "stream", "tools", "image", "unsupported_protocol", "large"}
	items := make([]string, len(keys))
	for i, key := range keys {
		body, protocol := asyncTestPlainBody, "chat_completions"
		switch key {
		case "stream":
			body = strings.Replace(body, `{"model"`, `{"stream":true,"model"`, 1)
		case "tools":
			body = strings.Replace(body, `{"model"`, `{"tools":[],"model"`, 1)
		case "image":
			body = strings.Replace(body, `"hello"`, `[{"type":"image_url"}]`, 1)
		case "unsupported_protocol":
			protocol = "responses"
		case "large":
			body = strings.Replace(body, "hello", strings.Repeat("x", asyncTextMaxItemBytes), 1)
		}
		items[i] = fmt.Sprintf(`{"idempotency_key":%q,"protocol":%q,"body":%s}`, key, protocol, body)
	}
	w := asyncTestPost(r, asyncBatchPath, `{"items":[`+strings.Join(items, ",")+`]}`)
	var got struct{ Items []asyncTextItemResponse }
	if w.Code != http.StatusOK || json.Unmarshal(w.Body.Bytes(), &got) != nil || len(got.Items) != len(items) || calls != 3 {
		t.Fatalf("wrong partial result: %d %s (calls %d)", w.Code, w.Body, calls)
	}
	for i, want := range []string{"", "queue_full", "idempotency_conflict", "unsupported_streaming", "unsupported_features", "unsupported_features", "unsupported_protocol", "item_too_large"} {
		row := got.Items[i]
		if row.Index != i || want == "" && (row.TaskID != asyncTestTaskID || row.Error != nil) || want != "" && (row.TaskID != "" || row.Error == nil || row.Error.Code != want) {
			t.Errorf("item %d = %+v, want %q", i, row, want)
		}
	}
}

func TestAsyncTextBatchGateEnvelopeAndAuthorization(t *testing.T) {
	if w := asyncTestPost(asyncTestRouter(false, asyncTestService{}), asyncBatchPath, `{}`); w.Code != http.StatusNotFound {
		t.Fatalf("disabled route status %d", w.Code)
	}
	r := asyncTestRouter(true, asyncTestService{})
	for _, body := range []string{`{"items":[]}`, `{"items":[],"items":[]}`, `{"items":[null]}` + strings.Repeat(" ", asyncTextMaxBatchBytes)} {
		want := http.StatusBadRequest
		if len(body) > asyncTextMaxBatchBytes {
			want = http.StatusRequestEntityTooLarge
		}
		if w := asyncTestPost(r, asyncBatchPath, body); w.Code != want {
			t.Errorf("body len %d: got %d, want %d", len(body), w.Code, want)
		}
	}
	for _, key := range []string{"", "sk-" + strings.Repeat("B", 43)} {
		for _, route := range []struct{ method, path string }{
			{http.MethodPost, asyncBatchPath}, {http.MethodPost, asyncBatchPath + "/status"}, {http.MethodGet, asyncBatchPath + "/tasks/" + asyncTestTaskID + "/result"},
		} {
			req := httptest.NewRequest(route.method, route.path, nil)
			if key != "" {
				req.Header.Set("Authorization", "Bearer "+key)
			}
			w := httptest.NewRecorder()
			r.ServeHTTP(w, req)
			if w.Code != http.StatusUnauthorized {
				t.Errorf("unauthorized %s = %d", route.path, w.Code)
			}
		}
	}
}

func TestAsyncTextScopedBatchStatusAndResult(t *testing.T) {
	other := "22222222-2222-4222-8222-222222222222"
	var resultErr error
	r := asyncTestRouter(true, asyncTestService{
		statuses: func(user, key string, ids []string) ([]generation.AsyncTextTaskStatus, error) {
			if user != "owner" || key != "key" || len(ids) != 1 || ids[0] != asyncTestTaskID {
				t.Fatalf("incorrect batch scope or IDs: %s %s %v", user, key, ids)
			}
			return []generation.AsyncTextTaskStatus{{TaskID: asyncTestTaskID}, {TaskID: other}}, nil
		},
		result: func(user, key, id string) (generation.AsyncTextTaskResult, error) {
			if user != "owner" || key != "key" || id != asyncTestTaskID {
				t.Fatalf("incorrect result scope or ID: %s %s %s", user, key, id)
			}
			return generation.AsyncTextTaskResult{TaskID: asyncTestTaskID, Text: "完整正文"}, resultErr
		},
	})
	w := asyncTestPost(r, asyncBatchPath+"/status", `{"task_ids":["`+asyncTestTaskID+`"]}`)
	if w.Code != http.StatusOK || !strings.Contains(w.Body.String(), asyncTestTaskID) || strings.Contains(w.Body.String(), other) {
		t.Fatalf("unexpected scoped status: %d %s", w.Code, w.Body)
	}
	for _, tc := range []struct {
		err  error
		want int
		body string
	}{{nil, http.StatusOK, "完整正文"}, {jobs.ErrNotFound, http.StatusNotFound, "task_not_found"}, {generation.ErrAsyncResultExpired, http.StatusGone, "result_expired"}, {generation.ErrAsyncResultPending, http.StatusConflict, "result_unavailable"}} {
		resultErr = tc.err
		req := httptest.NewRequest(http.MethodGet, asyncBatchPath+"/tasks/"+asyncTestTaskID+"/result", nil)
		req.Header.Set("Authorization", "Bearer "+gatewayTestKey)
		w := httptest.NewRecorder()
		r.ServeHTTP(w, req)
		if w.Code != tc.want || !strings.Contains(w.Body.String(), tc.body) || tc.err != nil && strings.Contains(w.Body.String(), "完整正文") {
			t.Errorf("result %v: %d %s", tc.err, w.Code, w.Body)
		}
	}
}

func TestAsyncTextOwnerStatusAndResultAreScopedByUserPrincipal(t *testing.T) {
	const ownerPath = "/api/v1/text/batches"
	const ownID = asyncTestTaskID
	const otherID = "22222222-2222-4222-8222-222222222222"
	var calls int
	svc := asyncTestService{
		statuses: func(user, key string, ids []string) ([]generation.AsyncTextTaskStatus, error) {
			calls++
			if user != "session-owner" || key != "" || len(ids) != 2 || ids[0] != ownID || ids[1] != otherID {
				t.Fatalf("invalid owner status scope: %s %s %v", user, key, ids)
			}
			return []generation.AsyncTextTaskStatus{{TaskID: ownID}}, nil
		},
		result: func(user, key, id string) (generation.AsyncTextTaskResult, error) {
			calls++
			if user != "session-owner" || key != "" {
				t.Fatalf("invalid owner result scope: %s %s", user, key)
			}
			if id != ownID {
				return generation.AsyncTextTaskResult{}, jobs.ErrNotFound
			}
			return generation.AsyncTextTaskResult{TaskID: id, Text: "owned"}, nil
		},
	}
	registered := gin.New()
	RegisterAsyncTextOwnerRoutes(registered, true, svc, &auth.Service{})
	w := asyncTestPost(registered, ownerPath+"/status", `{}`)
	if w.Code != http.StatusUnauthorized || w.Header().Get("Cache-Control") != "no-store" || calls != 0 {
		t.Fatalf("owner route accepts a Key as a session or caches response: %d %s", w.Code, w.Body)
	}
	if w := asyncTestPost(registered, ownerPath, `{}`); w.Code != http.StatusNotFound {
		t.Fatalf("session route unexpectedly permits submission: %d", w.Code)
	}
	r := gin.New()
	group := r.Group(ownerPath, func(c *gin.Context) {
		p := auth.Principal{Domain: auth.User, ID: "session-owner"}
		if c.Query("operator") != "" {
			p.Domain = auth.Operator
		}
		c.Set(principalKey, p)
	})
	registerAsyncTextReads(group, svc, asyncTextOwnerScope)
	w = asyncTestPost(r, ownerPath+"/status", `{"task_ids":["`+ownID+`","`+otherID+`"]}`)
	if w.Code != http.StatusOK || !strings.Contains(w.Body.String(), ownID) || strings.Contains(w.Body.String(), otherID) {
		t.Fatalf("owner statuses not filtered: %d %s", w.Code, w.Body)
	}
	for _, tc := range []struct {
		id, suffix string
		want       int
	}{{ownID, "", http.StatusOK}, {otherID, "", http.StatusNotFound}, {ownID, "?operator=1", http.StatusUnauthorized}} {
		w := httptest.NewRecorder()
		r.ServeHTTP(w, httptest.NewRequest(http.MethodGet, ownerPath+"/tasks/"+tc.id+"/result"+tc.suffix, nil))
		if w.Code != tc.want || (tc.want == http.StatusOK) != strings.Contains(w.Body.String(), `"text":"owned"`) {
			t.Errorf("unexpected owner result: %d %s", w.Code, w.Body)
		}
	}
	if calls != 3 {
		t.Fatalf("unverified owner read reached service: %d calls", calls)
	}
}
