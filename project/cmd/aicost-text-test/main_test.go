package main

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
)

type roundTripFunc func(*http.Request) (*http.Response, error)

func (f roundTripFunc) RoundTrip(req *http.Request) (*http.Response, error) { return f(req) }

func testTransport(t *testing.T, server *httptest.Server, check func(*http.Request)) http.RoundTripper {
	t.Helper()
	endpoint, err := url.Parse(server.URL)
	if err != nil {
		t.Fatal(err)
	}
	return roundTripFunc(func(req *http.Request) (*http.Response, error) {
		check(req)
		clone := req.Clone(req.Context())
		clone.URL.Scheme, clone.URL.Host, clone.Host = endpoint.Scheme, endpoint.Host, endpoint.Host
		return http.DefaultTransport.RoundTrip(clone)
	})
}

func TestDisabledAndInvalidConfigurationNeverSend(t *testing.T) {
	calls := 0
	transport := roundTripFunc(func(*http.Request) (*http.Response, error) {
		calls++
		t.Fatal("unexpected network request")
		return nil, nil
	})
	for _, env := range []map[string]string{
		{"AICOST_TOKEN": "secret", "AICOST_TEST_MODEL": "explicit"},
		{"AICOST_PAID_TEST_RUN": "1", "AICOST_TOKEN": "secret"},
		{"AICOST_PAID_TEST_RUN": "1", "AICOST_TEST_MODEL": "explicit"},
		{"AICOST_PAID_TEST_RUN": "1", "AICOST_TOKEN": "secret", "AICOST_TEST_MODEL": "bad\nmodel"},
		{"AICOST_PAID_TEST_RUN": "1", "AICOST_TOKEN": "bad\rsecret", "AICOST_TEST_MODEL": "explicit"},
	} {
		var out bytes.Buffer
		if err := run(context.Background(), func(k string) string { return env[k] }, transport, &out); err == nil {
			t.Fatalf("accepted invalid config: %v", env)
		}
		if strings.Contains(out.String(), "secret") {
			t.Fatal("leaked credential")
		}
	}
	if calls != 0 {
		t.Fatalf("sent %d requests", calls)
	}
}

func TestSingleBoundedStreamingPOSTAndSafeSummary(t *testing.T) {
	const secret = "sensitive-credential"
	const requestID = "private-request-id"
	const generated = "hidden generated text"
	calls := 0
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls++
		if r.Method != http.MethodPost || r.URL.Path != "/v1/chat/completions" {
			t.Errorf("unexpected route: %s %s", r.Method, r.URL.Path)
		}
		if r.Header.Get("Authorization") != "Bearer "+secret {
			t.Error("authorization missing")
		}
		if r.Header.Get("Accept") != "text/event-stream" || r.Header.Get("Content-Type") != "application/json" {
			t.Error("unexpected headers")
		}
		var body struct {
			Model         string `json:"model"`
			Stream        bool   `json:"stream"`
			StreamOptions struct {
				IncludeUsage bool `json:"include_usage"`
			} `json:"stream_options"`
			MaxTokens int                              `json:"max_tokens"`
			Messages  []struct{ Role, Content string } `json:"messages"`
		}
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
			t.Error(err)
		}
		if body.Model != "selected-low-cost-model" || !body.Stream || !body.StreamOptions.IncludeUsage || body.MaxTokens > 32 || body.MaxTokens <= 0 || len(body.Messages) != 1 || body.Messages[0].Role != "user" {
			t.Errorf("unexpected request: %+v", body)
		}
		w.Header().Set("Content-Type", "text/event-stream")
		w.Header().Set("X-Oneapi-Request-Id", requestID)
		io.WriteString(w, "data: {\"choices\":[{\"delta\":{\"content\":\""+generated+"\"}}]}\n\ndata: {\"usage\":{\"prompt_tokens\":11,\"completion_tokens\":4,\"total_tokens\":15}}\n\ndata: [DONE]\n\n")
	}))
	defer server.Close()
	transport := testTransport(t, server, func(r *http.Request) {
		if r.URL.String() != "https://www.aicost.me/v1/chat/completions" {
			t.Errorf("unexpected origin: %s", r.URL)
		}
	})
	var output bytes.Buffer
	env := map[string]string{"AICOST_PAID_TEST_RUN": "1", "AICOST_TOKEN": secret, "AICOST_TEST_MODEL": "selected-low-cost-model"}
	if err := run(context.Background(), func(k string) string { return env[k] }, transport, &output); err != nil {
		t.Fatal(err)
	}
	if calls != 1 {
		t.Fatalf("expected one POST, got %d", calls)
	}
	got := output.String()
	for _, sensitive := range []string{secret, requestID, generated, server.URL, "selected-low-cost-model"} {
		if strings.Contains(got, sensitive) {
			t.Fatalf("unsafe output: %q", got)
		}
	}
	for _, marker := range []string{"status=200", "usage=true", "request_id=true"} {
		if !strings.Contains(got, marker) {
			t.Errorf("missing %s: %q", marker, got)
		}
	}
}

func TestRedirectIsNotFollowedAndBodyIsNotPrinted(t *testing.T) {
	redirected := 0
	target := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) { redirected++ }))
	defer target.Close()
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Location", target.URL+"/secret")
		w.WriteHeader(http.StatusTemporaryRedirect)
		io.WriteString(w, "secret-error-body")
	}))
	defer server.Close()
	var output bytes.Buffer
	env := map[string]string{"AICOST_PAID_TEST_RUN": "1", "AICOST_TOKEN": "secret", "AICOST_TEST_MODEL": "explicit"}
	err := run(context.Background(), func(k string) string { return env[k] }, testTransport(t, server, func(*http.Request) {}), &output)
	if err == nil || redirected != 0 {
		t.Fatalf("redirect followed or accepted: %v %d", err, redirected)
	}
	if strings.Contains(output.String(), "secret") || !strings.Contains(output.String(), "status=307") {
		t.Fatalf("unsafe failure summary: %q", output.String())
	}
}

func TestOversizeAndIncompleteStreamRejected(t *testing.T) {
	for _, data := range []string{strings.Repeat("x", maxResponseBytes+1), "data: {\"choices\":[]}\n\n"} {
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			w.Header().Set("Content-Type", "text/event-stream")
			io.WriteString(w, data)
		}))
		var output bytes.Buffer
		env := map[string]string{"AICOST_PAID_TEST_RUN": "1", "AICOST_TOKEN": "secret", "AICOST_TEST_MODEL": "explicit"}
		if err := run(context.Background(), func(k string) string { return env[k] }, testTransport(t, server, func(*http.Request) {}), &output); err == nil {
			t.Error("accepted invalid stream")
		}
		if strings.Contains(output.String(), "secret") || strings.Contains(output.String(), "choices") {
			t.Errorf("unsafe output: %q", output.String())
		}
		server.Close()
	}
}
