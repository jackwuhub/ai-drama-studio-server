package aicostcatalog

import (
	"context"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"reflect"
	"slices"
	"strings"
	"sync"
	"testing"
	"testing/synctest"
	"time"

	"ai-drama-studio-server/internal/aicost"
	"ai-drama-studio-server/internal/background"
)

const snapshotFixtureCatalog = `{"success":true,"data":{"models":[{"model_name":"gpt-image-2","model_type":"language","supported_endpoint_types":["image-edit"],"description":"private-description","model_price":199,"group_ratios":{"secret-group":0.1}},{"model_name":"distributor-only","model_type":"video"}]}}`

type snapshotTestTransport func(*http.Request) (*http.Response, error)

func (f snapshotTestTransport) RoundTrip(req *http.Request) (*http.Response, error) { return f(req) }

type snapshotTestWriter func(context.Context, Snapshot) error

func (f snapshotTestWriter) save(ctx context.Context, s Snapshot) error { return f(ctx, s) }

type snapshotTestLog struct {
	mu   sync.Mutex
	text strings.Builder
}

func (l *snapshotTestLog) Write(p []byte) (int, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.text.Write(p)
}

func (l *snapshotTestLog) String() string {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.text.String()
}

type snapshotTestSource struct {
	ids        []string
	raw        string
	idsErr     error
	catalogErr error
}

func (s snapshotTestSource) FetchModelIDs(context.Context) ([]string, error) { return s.ids, s.idsErr }
func (s snapshotTestSource) FetchCatalog(context.Context) ([]byte, error) {
	return []byte(s.raw), s.catalogErr
}

func TestSnapshotWorkerStartupAndEveryThirtyMinutes(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		const credential = "sk-catalog-fixture-only"
		var mu sync.Mutex
		var paths []string
		var calls []Snapshot
		var failCatalog bool
		client, err := aicost.NewClient(credential, func(http.RoundTripper) http.RoundTripper {
			return snapshotTestTransport(func(req *http.Request) (*http.Response, error) {
				if req.Method != http.MethodGet || req.URL.Scheme != "https" || req.URL.Host != "www.aicost.me" ||
					req.URL.RawQuery != "" || req.Body != nil || req.Header.Get("Authorization") != "Bearer "+credential {
					panic("unexpected discovery request shape or credential")
				}
				if _, ok := req.Context().Deadline(); !ok {
					panic("discovery fetch has no bounded context")
				}
				mu.Lock()
				defer mu.Unlock()
				paths = append(paths, req.URL.Path)
				var body string
				switch req.URL.Path {
				case "/v1/models":
					body = `{"data":[{"id":"unknown-model"},{"id":"gpt-image-2"}]}`
				case "/api/distributor/models":
					if failCatalog {
						return nil, errors.New("private-failure-detail")
					}
					body = snapshotFixtureCatalog
				default:
					panic("unexpected discovery request path")
				}
				return &http.Response{StatusCode: http.StatusOK, Body: io.NopCloser(strings.NewReader(body))}, nil
			})
		})
		if err != nil {
			t.Fatal(err)
		}
		store := snapshotTestWriter(func(_ context.Context, snapshot Snapshot) error {
			mu.Lock()
			defer mu.Unlock()
			calls = append(calls, snapshot)
			return nil
		})
		getState := func() ([]string, []Snapshot) {
			mu.Lock()
			defer mu.Unlock()
			return slices.Clone(paths), slices.Clone(calls)
		}
		setFailCatalog := func(fail bool) {
			mu.Lock()
			defer mu.Unlock()
			failCatalog = fail
		}
		var logs snapshotTestLog
		logger := slog.New(slog.NewTextHandler(&logs, nil))
		ctx, cancel := context.WithCancel(t.Context())
		defer cancel()
		start := time.Now()
		done := make(chan struct{})
		go func() {
			defer close(done)
			background.Run(ctx, background.Job{Interval: 30 * time.Minute, Run: func(work context.Context) {
				if err := refreshSnapshot(work, client, store); err != nil && work.Err() == nil {
					logger.Warn("AICost candidate snapshot refresh failed", "stage", err.Error())
				}
			}})
		}()
		synctest.Wait()
		pair := []string{"/v1/models", "/api/distributor/models"}
		gotPaths, gotCalls := getState()
		if len(gotCalls) != 1 || !gotCalls[0].ObservedAt.Equal(start) || !reflect.DeepEqual(gotPaths, pair) {
			t.Fatalf("startup refresh did not run once: %v, %v", gotCalls, gotPaths)
		}
		candidates := gotCalls[0].Candidates
		if len(candidates) != 2 || candidates[0].ModelID != "gpt-image-2" || candidates[0].Kind != KindImage ||
			candidates[1].ModelID != "unknown-model" || candidates[1].Kind != KindUnknown {
			t.Fatalf("unexpected classification: %+v", candidates)
		}
		setFailCatalog(true)
		time.Sleep(29 * time.Minute)
		synctest.Wait()
		if gotPaths, _ := getState(); len(gotPaths) != 2 {
			t.Fatalf("refresh ran before the interval: %v", gotPaths)
		}
		time.Sleep(time.Minute)
		synctest.Wait()
		gotPaths, gotCalls = getState()
		if len(gotPaths) != 4 || len(gotCalls) != 1 || !strings.Contains(logs.String(), "stage=distributor") || strings.Contains(logs.String(), "private-failure-detail") {
			t.Fatalf("failed refresh should not publish: %v, %v, %s", gotPaths, gotCalls, &logs)
		}
		setFailCatalog(false)
		time.Sleep(30 * time.Minute)
		synctest.Wait()
		gotPaths, gotCalls = getState()
		if len(gotPaths) != 6 || len(gotCalls) != 2 || !gotCalls[1].ObservedAt.Equal(start.Add(time.Hour)) {
			t.Fatalf("next tick did not publish: %v, %v", gotPaths, gotCalls)
		}
		cancel()
		<-done
	})
}
