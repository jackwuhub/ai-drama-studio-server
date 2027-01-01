package aicost

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"ai-drama-studio-server/internal/upstream"
)

func TestResponseBillingAcceptsTaskWithoutLedgerHeader(t *testing.T) {
	client := testClient(t, func(w http.ResponseWriter, r *http.Request) {
		fmt.Fprint(w, `{"id":"task_1","status":"queued"}`)
	})
	hold := []byte(`{"model":"video","prompt":"hello"}`)
	if _, err := client.CreateVideoTracked(t.Context(), hold); !errors.Is(err, ErrResponse) {
		t.Fatalf("ledger mode must still require its tracking header: %v", err)
	}
	res, err := client.CreateVideoTracked(upstream.WithResponseBilling(t.Context()), hold)
	if err != nil || res.TaskID != "task_1" || res.RequestID != "" {
		t.Fatalf("response mode should use the verified original task: %+v %v", res, err)
	}
}

func TestVideoPathsAndHeaders(t *testing.T) {
	var paths []string
	c := testClient(t, func(w http.ResponseWriter, r *http.Request) {
		paths = append(paths, r.Method+" "+r.URL.RequestURI())
		if r.Header.Get("Authorization") != "Bearer test-secret" {
			t.Error("missing bearer credential")
		}
		switch r.URL.Path {
		case "/v1/videos":
			if r.Header.Get("Content-Type") != "application/json" || r.Header.Get("Accept") != "application/json" || r.ContentLength != int64(len(`{"model":"video","prompt":"hello"}`)) {
				t.Error("invalid JSON submission headers")
			}
			w.WriteHeader(http.StatusAccepted)
			fmt.Fprint(w, `{"id":"task_1","status":"queued"}`)
		case "/v1/videos/task_1":
			fmt.Fprint(w, `{"task_id":"task_1","status":"SUCCESS"}`)
		case "/v1/videos/task_1/content":
			w.Header().Set("Content-Type", "video/mp4")
			fmt.Fprint(w, "video bytes")
		default:
			t.Errorf("unexpected path: %s", r.URL.Path)
		}
	})
	body, err := c.CreateVideo(context.Background(), []byte(`{"model":"video","prompt":"hello"}`))
	if err != nil || !strings.Contains(string(body), "task_1") {
		t.Fatalf("create: %s %v", body, err)
	}
	body, err = c.GetVideo(context.Background(), "task_1")
	if err != nil || !strings.Contains(string(body), "SUCCESS") {
		t.Fatalf("get: %s %v", body, err)
	}
	body, err = c.GetVideoContent(context.Background(), "task_1")
	if err != nil || string(body) != "video bytes" {
		t.Fatalf("content: %s %v", body, err)
	}
	if got := strings.Join(paths, ","); got != "POST /v1/videos,GET /v1/videos/task_1,GET /v1/videos/task_1/content" {
		t.Fatalf("paths: %s", got)
	}
}

func TestVideoRejectsInputWithoutRequest(t *testing.T) {
	c := testClient(t, func(w http.ResponseWriter, r *http.Request) { t.Error("unexpected request") })
	for _, payload := range [][]byte{nil, []byte("[]"), []byte("invalid"), []byte(strings.Repeat("x", maxVideoRequestBytes+1))} {
		if _, err := c.CreateVideo(context.Background(), payload); !errors.Is(err, ErrVideoInput) {
			t.Fatalf("payload accepted: %v", err)
		}
	}
	for _, id := range []string{"", "../other", "https://attacker.invalid/", "x/y", "x?z", "x%2fy", "a.b", strings.Repeat("a", 201)} {
		if _, err := c.GetVideo(context.Background(), id); !errors.Is(err, ErrVideoInput) {
			t.Fatalf("query ID %q accepted: %v", id, err)
		}
		if _, err := c.GetVideoContent(context.Background(), id); !errors.Is(err, ErrVideoInput) {
			t.Fatalf("content ID %q accepted: %v", id, err)
		}
	}
}

func TestDocumentedVideoUpscaleStatusVariants(t *testing.T) {
	for _, phase := range []string{"QUEUED", "SUBMITTED", "NOT_START", "IN_PROGRESS", "SUCCESS", "success", "FAILURE", "failure"} {
		t.Run(phase, func(t *testing.T) {
			body := fmt.Sprintf(`{"id":"task_1","status":%q,"data":{"id":"task_inner","status":"processing"}}`, phase)
			status, err := parseVideoStatus([]byte(body))
			if err != nil || status.TaskID != "task_1" || status.Status != phase {
				t.Fatalf("documented status %q: %+v, %v", phase, status, err)
			}
		})
	}
	if _, err := parseVideoStatus([]byte(`{"id":"task_1","status":"SUCCESS","error":{"message":"failed"}}`)); !errors.Is(err, ErrResponse) {
		t.Fatalf("unexpected error on successful status was ignored: %v", err)
	}
}

func TestVideoRedirectErrorsAndLimits(t *testing.T) {
	for _, method := range []string{"create", "query", "content"} {
		for _, tc := range []struct {
			name   string
			status int
			body   string
			want   error
		}{
			{"redirect", http.StatusTemporaryRedirect, "secret test-secret", ErrStatus},
			{"upstream error", http.StatusBadRequest, "secret test-secret", ErrStatus},
			{"declared large", http.StatusOK, "small", ErrResponse},
			{"streamed large", http.StatusOK, "", ErrResponse},
		} {
			t.Run(method+"/"+tc.name, func(t *testing.T) {
				outside := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { t.Error("credential escaped origin") }))
				defer outside.Close()
				c := testClient(t, func(w http.ResponseWriter, r *http.Request) {
					if tc.name == "redirect" {
						w.Header().Set("Location", outside.URL+"/test-secret")
					}
					if tc.name == "declared large" {
						limit := maxResponseBytes
						if method == "content" {
							limit = maxVideoContentBytes
						}
						w.Header().Set("Content-Length", fmt.Sprint(limit+1))
					}
					w.WriteHeader(tc.status)
					if tc.name == "streamed large" {
						limit := maxResponseBytes
						if method == "content" {
							limit = maxVideoContentBytes
						}
						chunk := strings.Repeat("x", 8192)
						for n := 0; n <= limit; n += len(chunk) {
							if _, err := fmt.Fprint(w, chunk); err != nil {
								break
							}
						}
					} else {
						fmt.Fprint(w, tc.body)
					}
				})
				var err error
				switch method {
				case "create":
					_, err = c.CreateVideo(context.Background(), []byte(`{"model":"x"}`))
				case "query":
					_, err = c.GetVideo(context.Background(), "task_1")
				case "content":
					_, err = c.GetVideoContent(context.Background(), "task_1")
				}
				if !errors.Is(err, tc.want) || strings.Contains(fmt.Sprint(err), "test-secret") {
					t.Fatalf("unexpected or leaked error: %v", err)
				}
			})
		}
	}
}

func TestVideoCancellationAndNoRetry(t *testing.T) {
	var requests atomic.Int32
	c := testClient(t, func(w http.ResponseWriter, r *http.Request) {
		requests.Add(1)
		if _, err := io.Copy(io.Discard, r.Body); err != nil {
			t.Errorf("read request body: %v", err)
		}
		<-r.Context().Done()
	})
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Millisecond)
	defer cancel()
	_, err := c.CreateVideo(ctx, []byte(`{"model":"x"}`))
	if !errors.Is(err, context.DeadlineExceeded) || requests.Load() != 1 {
		t.Fatalf("unknown submission outcome should not be retried: %v; requests=%d", err, requests.Load())
	}
	ctx, cancel = context.WithCancel(context.Background())
	cancel()
	_, err = c.GetVideo(ctx, "task_1")
	if !errors.Is(err, context.Canceled) || requests.Load() != 1 {
		t.Fatalf("query cancellation: %v; requests=%d", err, requests.Load())
	}
}

func TestVideoSubmitHasIndependentDeadline(t *testing.T) {
	c, err := newClient("https://example.invalid", "test-secret")
	if err != nil {
		t.Fatal(err)
	}
	c.http.Transport = catalogRoundTripper(func(r *http.Request) (*http.Response, error) {
		deadline, ok := r.Context().Deadline()
		if !ok {
			t.Fatal("missing request deadline")
		}
		remaining := time.Until(deadline)
		switch r.Method {
		case http.MethodPost:
			if remaining < videoSubmitTimeout-time.Second || remaining > videoSubmitTimeout {
				t.Fatalf("video submission deadline: %v", remaining)
			}
			if r.GetBody != nil {
				t.Fatal("video submission must not be replayable")
			}
		case http.MethodGet:
			if remaining > requestTimeout || remaining < requestTimeout-time.Second {
				t.Fatalf("video query deadline changed: %v", remaining)
			}
		}
		return &http.Response{StatusCode: http.StatusOK, Header: make(http.Header), Body: io.NopCloser(strings.NewReader("{}"))}, nil
	})
	if _, err := c.CreateVideo(t.Context(), []byte(`{"model":"video"}`)); err != nil {
		t.Fatal(err)
	}
	if _, err := c.GetVideo(t.Context(), "task_1"); err != nil {
		t.Fatal(err)
	}
}
