package aicost

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

func testClient(t *testing.T, handler http.HandlerFunc) *Client {
	t.Helper()
	server := httptest.NewServer(handler)
	t.Cleanup(server.Close)
	client, err := newClient(server.URL, "test-secret")
	if err != nil {
		t.Fatal(err)
	}
	return client
}

func TestFetchDiscovery(t *testing.T) {
	var visited []string
	c := testClient(t, func(w http.ResponseWriter, r *http.Request) {
		visited = append(visited, r.URL.Path)
		wantAuth := "Bearer test-secret"
		if r.URL.Path == "/api/distributor/models" {
			wantAuth = "Bearer sk-test-secret"
		}
		if r.Method != http.MethodGet || r.Header.Get("Authorization") != wantAuth || r.Header.Get("Accept") != "application/json" {
			t.Error("incorrect read-only discovery request")
		}
		switch r.URL.Path {
		case "/v1/models":
			fmt.Fprint(w, `{"object":"list","data":[{"id":"a","extra":5},{"id":"b"}]}`)
		case "/api/distributor/models":
			fmt.Fprint(w, `{"success":true,"data":{"catalog_version":"digest","models":[{"model_name":"a","quota_type":1,"unknown":"keep"}]}}`)
		default:
			t.Errorf("unexpected path: %s", r.URL.Path)
		}
	})
	ids, err := c.FetchModelIDs(context.Background())
	if err != nil || len(ids) != 2 || ids[0] != "a" || ids[1] != "b" {
		t.Fatalf("IDs: %v, %v", ids, err)
	}
	data, err := c.FetchCatalog(context.Background())
	if err != nil || !strings.Contains(string(data), `"unknown":"keep"`) {
		t.Fatalf("catalog: %v", err)
	}
	if len(visited) != 2 {
		t.Fatalf("visited %v", visited)
	}
}

func TestFetchCatalogUsesConfiguredPrefixedToken(t *testing.T) {
	t.Setenv("AICOST_TOKEN", "sk-test-secret")
	c, err := NewFromEnv("AICOST_TOKEN")
	if err != nil {
		t.Fatal(err)
	}
	c.http.Transport = catalogRoundTripper(func(r *http.Request) (*http.Response, error) {
		if r.Method != http.MethodGet || r.URL.String() != "https://www.aicost.me/api/distributor/models" ||
			r.Header.Get("Authorization") != "Bearer sk-test-secret" || r.Body != nil {
			t.Error("incorrect distributor catalog request")
		}
		w := httptest.NewRecorder()
		fmt.Fprint(w, `{"success":true,"data":{"models":[{"model_name":"a"}]}}`)
		return w.Result(), nil
	})
	if _, err := c.FetchCatalog(t.Context()); err != nil {
		t.Fatal(err)
	}
}

type catalogRoundTripper func(*http.Request) (*http.Response, error)

func (f catalogRoundTripper) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

func TestRejectsMalformedResponses(t *testing.T) {
	tests := []struct {
		name   string
		path   string
		status int
		body   string
		want   error
	}{
		{"http error redacted", "/v1/models", 401, `{"token":"test-secret"}`, ErrStatus},
		{"redirect", "/v1/models", 302, `redirect`, ErrStatus},
		{"json failure", "/v1/models", 200, `{"data":[]`, ErrResponse},
		{"missing model list", "/v1/models", 200, `{"object":"list"}`, ErrResponse},
		{"null model list", "/v1/models", 200, `{"data":null}`, ErrResponse},
		{"missing ids", "/v1/models", 200, `{"data":[{}]}`, ErrResponse},
		{"duplicate ids", "/v1/models", 200, `{"data":[{"id":"x"},{"id":"x"}]}`, ErrResponse},
		{"catalog failure envelope", "/api/distributor/models", 200, `{"success":false,"message":"test-secret"}`, ErrResponse},
		{"catalog missing name", "/api/distributor/models", 200, `{"success":true,"data":{"models":[{}]}}`, ErrResponse},
		{"oversized body", "/v1/models", 200, strings.Repeat("x", maxResponseBytes+1), ErrResponse},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			c := testClient(t, func(w http.ResponseWriter, r *http.Request) {
				if tt.status == 302 {
					w.Header().Set("Location", "http://attacker.invalid/")
				}
				w.WriteHeader(tt.status)
				fmt.Fprint(w, tt.body)
			})
			var err error
			if tt.path == "/v1/models" {
				_, err = c.FetchModelIDs(context.Background())
			} else {
				_, err = c.FetchCatalog(context.Background())
			}
			if !errors.Is(err, tt.want) || strings.Contains(fmt.Sprint(err), "test-secret") {
				t.Fatalf("error type or redaction failed: %v", err)
			}
		})
	}
}

func TestFetchModelIDsAcceptsExplicitEmptyList(t *testing.T) {
	c := testClient(t, func(w http.ResponseWriter, _ *http.Request) { fmt.Fprint(w, `{"object":"list","data":[]}`) })
	ids, err := c.FetchModelIDs(t.Context())
	if err != nil || ids == nil || len(ids) != 0 {
		t.Fatalf("empty visibility list treated as unavailable: %v, %v", ids, err)
	}
}

func TestTimeoutAndCredential(t *testing.T) {
	for _, token := range []string{"", " bad", "bad\r\nHeader: injected"} {
		if _, err := newClient(trustedOrigin, token); !errors.Is(err, ErrCredential) {
			t.Fatalf("credential accepted or leaked: %q %v", token, err)
		}
	}
	cRedacted, _ := newClient(trustedOrigin, "test-secret")
	if strings.Contains(fmt.Sprintf("%+v %#v", cRedacted, cRedacted), "test-secret") {
		t.Fatal("credential leaked through formatting")
	}
	c := testClient(t, func(w http.ResponseWriter, r *http.Request) { <-r.Context().Done() })
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Millisecond)
	defer cancel()
	_, err := c.FetchCatalog(ctx)
	if !errors.Is(err, ErrTransport) {
		t.Fatalf("expected redacted transport timeout: %v", err)
	}
}
