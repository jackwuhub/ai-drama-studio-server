package aicosttest

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"sync"
	"testing"
)

// Only tests replace the fixed production origin with an in-process server.
func testClient(t *testing.T, server *httptest.Server) *Client {
	t.Helper()
	c, err := NewClient("test-secret")
	if err != nil {
		t.Fatal(err)
	}
	c.origin = server.URL
	c.http.Transport = server.Client().Transport
	return c
}

func TestMediaRoundTripProducesOnlySafeSummaries(t *testing.T) {
	var calls []string
	var mu sync.Mutex
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		calls = append(calls, r.Method+" "+r.URL.Path)
		mu.Unlock()
		if r.Header.Get("Authorization") != "Bearer test-secret" {
			t.Errorf("unexpected Authorization header")
		}
		switch r.URL.Path {
		case "/v1/images/generations":
			w.Header().Set("X-Oneapi-Request-Id", "req_123")
			var payload struct {
				Model, Prompt, Size, Quality, Moderation string
				OutputFormat                             string `json:"output_format"`
				N                                        int
			}
			if err := json.NewDecoder(r.Body).Decode(&payload); err != nil || payload.Model != "gpt-image-2" || payload.Prompt != imagePrompt || payload.N != 1 || payload.Size != "1024x1024" || payload.Quality != "auto" || payload.OutputFormat != "jpeg" || payload.Moderation != "auto" {
				t.Errorf("image payload invalid: %v", err)
			}
			io.WriteString(w, `{"data":[{"url":"https://secret.invalid/image?token=sensitive"}]}`)
		case "/v1/videos":
			var payload struct {
				Model, Prompt, Resolution string
				AspectRatio               string `json:"aspect_ratio"`
				Seconds                   int
			}
			if err := json.NewDecoder(r.Body).Decode(&payload); err != nil || payload.Model != "explicit-video" || payload.Prompt != videoPrompt || payload.Seconds != 5 || payload.Resolution != "480p" || payload.AspectRatio != "16:9" {
				t.Errorf("video payload invalid: %v", err)
			}
			io.WriteString(w, `{"task_id":"task_123","status":"NOT_START","url":"https://secret.invalid/video"}`)
		case "/v1/videos/task_123":
			io.WriteString(w, `{"id":"task_123","task_id":"task_123","status":"SUCCESS","video_url":"https://secret.invalid/video"}`)
		default:
			t.Errorf("unexpected request path")
		}
	}))
	defer server.Close()
	c := testClient(t, server)
	if c.origin == trustedOrigin {
		t.Fatal("test origin not replaced")
	}
	img, err := c.GenerateImage(context.Background(), "gpt-image-2")
	if err != nil || img.Count != 1 || img.RequestID != "req_123" || img.Shape != "image shape keys=data data=array-count=1 status=absent" || img.Diagnostic.Outcome != "parsed_shape" {
		t.Fatalf("image summary: %+v, %v", img, err)
	}
	video, err := c.CreateVideo(context.Background(), "explicit-video", 5, "480p", "16:9")
	if err != nil || video != (VideoSummary{TaskID: "task_123", Status: "NOT_START"}) {
		t.Fatalf("video summary: %+v, %v", video, err)
	}
	video, err = c.GetVideo(context.Background(), video.TaskID)
	if err != nil || video.Status != "SUCCESS" {
		t.Fatalf("video state: %+v, %v", video, err)
	}
	if len(calls) != 3 || calls[0] != "POST /v1/images/generations" || calls[1] != "POST /v1/videos" || calls[2] != "GET /v1/videos/task_123" {
		t.Fatalf("unexpected calls: %v", calls)
	}
	if strings.Contains(strings.Join([]string{c.String(), c.GoString()}, " "), "test-secret") {
		t.Fatal("credential exposed")
	}
}

func TestInputRejectedBeforeAnyNetworkRequest(t *testing.T) {
	requests := 0
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { requests++ }))
	defer server.Close()
	c := testClient(t, server)
	for _, model := range []string{"", "a b", "../../private", "a?token=x", strings.Repeat("x", 201), "other-image"} {
		if _, err := c.GenerateImage(context.Background(), model); !errors.Is(err, ErrInput) {
			t.Errorf("model %q: %v", model, err)
		}
	}
	for _, seconds := range []int{0, -1, 4, 16, 61} {
		if _, err := c.CreateVideo(context.Background(), "video-model", seconds, "480p", "16:9"); !errors.Is(err, ErrInput) {
			t.Errorf("duration %d: %v", seconds, err)
		}
	}
	for _, tc := range []struct{ model, resolution, ratio string }{
		{"", "480p", "16:9"}, {"video-model", "", "16:9"},
		{"video-model", "1080p", "16:9"}, {"video-model", "480p", ""},
		{"video-model", "480p", "4:3"},
	} {
		if _, err := c.CreateVideo(context.Background(), tc.model, 5, tc.resolution, tc.ratio); !errors.Is(err, ErrInput) {
			t.Errorf("video settings %+v: %v", tc, err)
		}
	}
	for _, id := range []string{"", "../escape", "task/id", "task?token=x", strings.Repeat("x", 129)} {
		if _, err := c.GetVideo(context.Background(), id); !errors.Is(err, ErrInput) {
			t.Errorf("task ID %q: %v", id, err)
		}
		if _, err := c.GetImage(context.Background(), id); !errors.Is(err, ErrInput) {
			t.Errorf("image task ID %q: %v", id, err)
		}
	}
	if requests != 0 {
		t.Fatalf("invalid inputs made %d requests", requests)
	}
	for _, token := range []string{"", " token", "token\nInjected: yes"} {
		if _, err := NewClient(token); !errors.Is(err, ErrInput) {
			t.Errorf("credential validation failed: %v", err)
		}
	}
}

func TestRedirectNotFollowedAndPostNotRetried(t *testing.T) {
	redirected := 0
	other := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { redirected++ }))
	defer other.Close()
	requests := 0
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		requests++
		w.Header().Set("Location", other.URL+"/steal")
		w.WriteHeader(http.StatusTemporaryRedirect)
		io.WriteString(w, `{"secret":"do not leak"}`)
	}))
	defer server.Close()
	c := testClient(t, server)
	if _, err := c.CreateVideo(context.Background(), "model", 5, "480p", "16:9"); !errors.Is(err, ErrStatus) || strings.Contains(err.Error(), "secret") {
		t.Fatalf("unexpected redirection result: %v", err)
	}
	if requests != 1 || redirected != 0 {
		t.Fatalf("redirect or retry occurred: source=%d destination=%d", requests, redirected)
	}
}

func TestMalformedOversizeAndSensitiveErrors(t *testing.T) {
	response := `{"id":"task-1","status":"processing"}`
	var mu sync.Mutex
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		defer mu.Unlock()
		w.Header().Set("X-Oneapi-Request-Id", "req_123")
		io.WriteString(w, response)
	}))
	defer server.Close()
	c := testClient(t, server)
	for _, body := range []string{`{"id":"task-1","status":"unknown"}`, `{"id":"different","status":"queued"}`, `{"id":"task-1","status":"queued"} trailing`, strings.Repeat("x", maxJSONBytes+1)} {
		mu.Lock()
		response = body
		mu.Unlock()
		if _, err := c.GetVideo(context.Background(), "task-1"); !errors.Is(err, ErrResponse) {
			t.Errorf("invalid response accepted: %v", err)
		}
	}
	mu.Lock()
	response = `{"data":[{"url":"","b64_json":""}]}`
	mu.Unlock()
	if _, err := c.GenerateImage(context.Background(), "gpt-image-2"); !errors.Is(err, ErrResponse) {
		t.Fatalf("invalid image accepted: %v", err)
	}
}

func TestImageResponsesDoNotRetainImageContents(t *testing.T) {
	var mu sync.Mutex
	response := `{"data":[{"b64_json":"sensitive-base64"}]}`
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		defer mu.Unlock()
		w.Header().Set("X-Oneapi-Request-Id", "req_123")
		io.WriteString(w, response)
	}))
	defer server.Close()
	c := testClient(t, server)
	for _, tc := range []struct {
		body string
		want ImageSummary
	}{
		{`{"data":[{"b64_json":"sensitive-base64"}]}`, ImageSummary{Count: 1}},
		{`{"data":[{"url":"https://secret.invalid/image?token=sensitive"}]}`, ImageSummary{Count: 1}},
		{`{"task_id":"task_456","status":"pending","url":"https://secret.invalid/image"}`, ImageSummary{TaskID: "task_456", Status: "pending"}},
	} {
		mu.Lock()
		response = tc.body
		mu.Unlock()
		got, err := c.GenerateImage(context.Background(), "gpt-image-2")
		tc.want.RequestID = "req_123"
		tc.want.Shape = ImageShapeDiagnostic(imageShapeError([]byte(tc.body)))
		tc.want.Diagnostic = ImageDiagnostic{HTTPStatus: 200, ContentType: "text", ContentLength: "within_limit", ReadBytes: len(tc.body), Outcome: "parsed_shape"}
		if err != nil || got != tc.want || strings.Contains(got.TaskID, "secret") {
			t.Fatalf("image response: got %+v, %v want %+v", got, err, tc.want)
		}
	}
	for _, invalid := range []string{
		`{"task_id":"task/escape","status":"pending"}`,
		`{"task_id":"task_456","status":"unknown"}`,
		`{"task_id":"task_456","status":"pending","data":[{"url":"https://secret.invalid"}]}`,
		`{"data":[{"url":"https://secret.invalid"},{"b64_json":"sensitive"}]}`,
	} {
		mu.Lock()
		response = invalid
		mu.Unlock()
		if _, err := c.GenerateImage(context.Background(), "gpt-image-2"); !errors.Is(err, ErrResponse) {
			t.Errorf("accepted invalid response: %v", err)
		}
	}
}

func TestDocumentedVideoStatusesAndIdentifiers(t *testing.T) {
	for _, status := range []string{"queued", "NOT_START", "IN_PROGRESS", "processing", "running", "SUCCESS", "succeeded", "completed", "FAILURE", "failed"} {
		for _, idField := range []string{"id", "task_id"} {
			body, _ := json.Marshal(map[string]string{idField: "task_123", "status": status, "result_url": "https://secret.invalid/result"})
			got, err := parseVideo(body)
			if err != nil || got != (VideoSummary{TaskID: "task_123", Status: status}) {
				t.Errorf("status %q field %q: %+v %v", status, idField, got, err)
			}
		}
	}
	if _, err := parseVideo([]byte(`{"id":"task_123","task_id":"other","status":"queued"}`)); !errors.Is(err, ErrResponse) {
		t.Errorf("conflicting task IDs accepted: %v", err)
	}
}

func TestImageReadOnlyTaskQuery(t *testing.T) {
	var paths []string
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		paths = append(paths, r.Method+" "+r.URL.RequestURI())
		if r.Method != http.MethodGet || r.URL.Path != "/v1/images/generations/task_123" || r.URL.RawQuery != "" || r.Header.Get("Authorization") != "Bearer test-secret" {
			t.Errorf("unexpected image query method, path, query or auth")
		}
		io.WriteString(w, `{"task_id":"task_123","status":"pending","url":"https://secret.invalid/private"}`)
	}))
	defer server.Close()
	c := testClient(t, server)
	got, err := c.GetImage(context.Background(), "task_123")
	if err != nil || got != (ImageSummary{TaskID: "task_123", Status: "pending"}) {
		t.Fatalf("image task summary: %+v %v", got, err)
	}
	if len(paths) != 1 || paths[0] != "GET /v1/images/generations/task_123" {
		t.Fatalf("image query not strictly read-only: %v", paths)
	}
}

func TestImageEnvelopeFixturesAndRedactedShape(t *testing.T) {
	var mu sync.Mutex
	response := ""
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		defer mu.Unlock()
		w.Header().Set("X-Oneapi-Request-Id", "req_123")
		io.WriteString(w, response)
	}))
	defer server.Close()
	c := testClient(t, server)
	fixtures := []struct {
		body string
		want ImageSummary
		bad  bool
	}{
		{`{"data":[{"url":"https://secret.invalid/private"}]}`, ImageSummary{Count: 1}, false},
		{`{"data":[{"b64_json":"secret-base64"}]}`, ImageSummary{Count: 1}, false},
		{`{"task_id":"task_123","status":"pending"}`, ImageSummary{TaskID: "task_123", Status: "pending"}, false},
		{`{"data":{"data":[{"b64_json":"secret-base64"}]}}`, ImageSummary{Count: 1}, false},
		{`{"data":{"task_id":"task_123","status":"processing"}}`, ImageSummary{TaskID: "task_123", Status: "processing"}, false},
		{`{"data":{"url":"https://secret.invalid/private"}}`, ImageSummary{Count: 1}, false},
		{`{"data":{"unexpected":"secret-base64"},"unsafe-secret":"private","status":"secret-status"}`, ImageSummary{}, true},
		{`{"data":[{"url":"https://secret.invalid/private","b64_json":"secret-base64"}]}`, ImageSummary{}, true},
		{`{"data":[{"url":"https://secret.invalid/private"},{"url":"https://secret.invalid/other"}]}`, ImageSummary{}, true},
		{`{"data":null}`, ImageSummary{}, true},
	}
	for _, fixture := range fixtures {
		mu.Lock()
		response = fixture.body
		mu.Unlock()
		got, err := c.GenerateImage(context.Background(), "gpt-image-2")
		fixture.want.RequestID = "req_123"
		fixture.want.Shape = ImageShapeDiagnostic(imageShapeError([]byte(fixture.body)))
		fixture.want.Diagnostic = ImageDiagnostic{HTTPStatus: 200, ContentType: "text", ContentLength: "within_limit", ReadBytes: len(fixture.body), Outcome: "parsed_shape"}
		if fixture.bad && (!errors.Is(err, ErrResponse) || got.RequestID != "req_123") || !fixture.bad && (err != nil || got != fixture.want) {
			t.Errorf("fixture result mismatch: %+v %v", got, err)
		}
		text := got.TaskID
		if err != nil {
			text += err.Error()
		}
		for _, secret := range []string{"secret-base64", "secret.invalid", "unsafe-secret", "private", "secret-status", "unexpected"} {
			if strings.Contains(text, secret) {
				t.Errorf("image result exposed sensitive response content")
			}
		}
	}
	for _, fixture := range []struct{ body, expected string }{
		{`{"data":{"unexpected":"secret-base64"},"unsafe-secret":"private","status":"secret-status"}`, "keys=data,status data=object status=unknown"},
		{`{"data":[{"url":"secret"},{"url":"other"}],"status":"pending"}`, "keys=data,status data=array-count=2 status=pending"},
	} {
		err := imageShapeError([]byte(fixture.body))
		if !strings.Contains(err.Error(), fixture.expected) {
			t.Errorf("shape diagnostic missing bounded metadata: %v", err)
		}
	}
}

func TestImagePostRequestIDSurvivesStatusShapeAndOversize(t *testing.T) {
	for _, tc := range []struct {
		name, header, body string
		status             int
		wantID             string
		shape              string
	}{
		{"unknown-shape", "req_abc", `{"data":{"mystery":"https://secret.invalid/base64"}}`, 200, "req_abc", "keys=data data=object"},
		{"http-error", "req_err", `{"secret":"https://secret.invalid/base64"}`, 429, "req_err", "unavailable"},
		{"oversize", "req_big", strings.Repeat("x", maxJSONBytes+1), 200, "req_big", "unavailable"},
		{"missing-id", "", `{"data":[{"url":"https://secret.invalid/image"}]}`, 200, "", "unavailable"},
		{"unsafe-id", "req/secret", `{"data":[{"url":"https://secret.invalid/image"}]}`, 200, "", "unavailable"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			calls := 0
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				calls++
				if r.Method != http.MethodPost {
					t.Errorf("unexpected method %s", r.Method)
				}
				if tc.header != "" {
					w.Header().Set("X-Oneapi-Request-Id", tc.header)
				}
				w.WriteHeader(tc.status)
				io.WriteString(w, tc.body)
			}))
			defer server.Close()
			result, err := testClient(t, server).GenerateImage(context.Background(), "gpt-image-2")
			if calls != 1 || !errors.Is(err, ErrResponse) && tc.status == 200 || tc.status == 429 && !errors.Is(err, ErrStatus) || result.RequestID != tc.wantID || !strings.Contains(ImageShapeDiagnostic(err), tc.shape) {
				t.Fatalf("result=%+v err=%v calls=%d", result, err, calls)
			}
			if strings.Contains(result.RequestID+err.Error(), "secret.invalid") {
				t.Fatal("sensitive response leaked")
			}
		})
	}
}

func TestImageTaskQueryRejectsMismatchedAndUnrecognizedResponse(t *testing.T) {
	response := `{"task_id":"different","status":"pending"}`
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { io.WriteString(w, response) }))
	defer server.Close()
	c := testClient(t, server)
	for _, body := range []string{response, `{"data":[{"b64_json":"secret-base64"}]}`, `{"task_id":"task_123","status":"alien"}`} {
		response = body
		if _, err := c.GetImage(context.Background(), "task_123"); !errors.Is(err, ErrResponse) {
			t.Errorf("accepted ambiguous task query: %v", err)
		}
	}
}

func TestImagePostSafeTransportDiagnostics(t *testing.T) {
	secret := "private-token://secret.invalid/base64"
	for _, tc := range []struct {
		name, contentType, body string
		status, declared        int
		chunked                 bool
		want                    ImageDiagnostic
	}{
		{"declared-oversize", "application/json", "", 200, maxJSONBytes + 1, false,
			ImageDiagnostic{200, "json", "over_limit", 0, "oversize"}},
		{"chunked-oversize", "application/octet-stream", strings.Repeat("x", maxJSONBytes+2), 200, 0, true,
			ImageDiagnostic{200, "other", "unknown", maxJSONBytes + 1, "oversize"}},
		{"non-json", "text/plain", secret, 200, 0, false,
			ImageDiagnostic{200, "text", "within_limit", len(secret), "invalid_json"}},
		{"json-array", "application/json", `["` + secret + `"]`, 200, 0, false,
			ImageDiagnostic{200, "json", "within_limit", len(secret) + 4, "not_object"}},
		{"server-error", "text/html", "<secret>" + secret, 503, 0, false,
			ImageDiagnostic{503, "text", "within_limit", 0, "unread"}},
		{"unknown-shape", "application/problem+json", `{"data":{"unknown":"` + secret + `"}}`, 200, 0, false,
			ImageDiagnostic{200, "json", "within_limit", len(`{"data":{"unknown":"` + secret + `"}}`), "parsed_shape"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				w.Header().Set("X-Oneapi-Request-Id", "req_safe")
				w.Header().Set("X-Sensitive", secret)
				w.Header().Set("Content-Type", tc.contentType)
				if tc.declared > 0 {
					w.Header().Set("Content-Length", strconv.Itoa(tc.declared))
				} else if !tc.chunked {
					w.Header().Set("Content-Length", strconv.Itoa(len(tc.body)))
				}
				w.WriteHeader(tc.status)
				if tc.chunked {
					w.(http.Flusher).Flush()
				}
				io.WriteString(w, tc.body)
			}))
			defer server.Close()
			got, err := testClient(t, server).GenerateImage(context.Background(), "gpt-image-2")
			if got.RequestID != "req_safe" || got.Diagnostic != tc.want || SafeImageDiagnostic(got.Diagnostic) != tc.want {
				t.Fatalf("unexpected diagnostic: got=%+v want=%+v", got.Diagnostic, tc.want)
			}
			if tc.status == 503 && !errors.Is(err, ErrStatus) || tc.status == 200 && tc.name != "unknown-shape" && !errors.Is(err, ErrResponse) || tc.name == "unknown-shape" && !errors.Is(err, ErrResponse) {
				t.Fatalf("unexpected error: %v", err)
			}
			if strings.Contains(fmt.Sprint(got, err), secret) {
				t.Fatal("sensitive header/body leaked")
			}
		})
	}
}

func TestImagePostNoResponseAndUntrustedDiagnostic(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {}))
	c := testClient(t, server)
	server.Close()
	result, err := c.GenerateImage(context.Background(), "gpt-image-2")
	if !errors.Is(err, ErrTransport) || result.RequestID != "" || result.Diagnostic != (ImageDiagnostic{Outcome: "unknown"}) {
		t.Fatalf("no-response diagnosis: %+v %v", result, err)
	}
	for _, bad := range []ImageDiagnostic{
		{HTTPStatus: 200, ContentType: "https://secret.invalid", ContentLength: "within_limit", Outcome: "unread"},
		{HTTPStatus: 200, ContentType: "json", ContentLength: "secret", Outcome: "unread"},
		{HTTPStatus: 200, ContentType: "json", ContentLength: "within_limit", Outcome: "secret"},
		{HTTPStatus: 200, ContentType: "json", ContentLength: "within_limit", ReadBytes: maxJSONBytes + 2, Outcome: "parsed_shape"},
	} {
		if got := SafeImageDiagnostic(bad); got != (ImageDiagnostic{Outcome: "unknown"}) {
			t.Errorf("unsafe diagnostic accepted: %+v", got)
		}
	}
}
