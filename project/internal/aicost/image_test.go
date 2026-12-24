package aicost

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
)

const imagePayload = `{"model":"gpt-image-2","prompt":"paper lighthouse","n":1}`

func TestCreateImageRequestAndPrivateReference(t *testing.T) {
	const reference = "https://www.aicost.me/image.jpg?signature=private-value"
	var calls atomic.Int32
	c := testClient(t, func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		if r.Method != http.MethodPost || r.URL.RequestURI() != "/v1/images/generations" ||
			r.Header.Get("Content-Type") != "application/json" || r.Header.Get("Accept") != "application/json" ||
			r.Header.Get("Authorization") != "Bearer test-secret" {
			t.Error("unexpected image request method, path or headers")
		}
		body, err := io.ReadAll(r.Body)
		if err != nil || string(body) != imagePayload {
			t.Error("image request payload changed")
		}
		w.Header().Set("X-Oneapi-Request-Id", "req_abc-123")
		fmt.Fprintf(w, `{"created":123,"data":[{"url":%q}]}`, reference)
	})
	result, err := c.CreateImage(context.Background(), json.RawMessage(imagePayload))
	if err != nil || calls.Load() != 1 || result.RequestID != "req_abc-123" || result.ResultReference() != reference ||
		result.TaskID != "" || result.Status != "" || result.ImageBytes() != nil {
		t.Fatalf("unexpected image result: %v (%v), calls=%d", result, err, calls.Load())
	}
	encoded, err := json.Marshal(result)
	if err != nil || strings.Contains(string(encoded), "private-value") ||
		strings.Contains(fmt.Sprintf("%v %+v %#v", result, result, result), "private-value") {
		t.Fatal("image reference leaked through formatting or serialization")
	}
}

func TestEditImageMultipartRequest(t *testing.T) {
	const image = "reference image bytes"
	c := testClient(t, func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost || r.URL.RequestURI() != "/v1/images/edits" ||
			r.Header.Get("Authorization") != "Bearer test-secret" {
			t.Error("unexpected image edit method, path or credentials")
		}
		file, header, err := r.FormFile("image[]")
		if err != nil {
			t.Error(err)
			return
		}
		defer file.Close()
		data, err := io.ReadAll(file)
		if err != nil || string(data) != image || header.Filename != "reference.png" || header.Header.Get("Content-Type") != "image/png" {
			t.Error("reference upload changed")
		}
		if r.FormValue("model") != "gpt-image-2" || r.FormValue("prompt") != "paper lighthouse" || r.FormValue("n") != "1" {
			t.Error("unexpected image edit text fields")
		}
		w.Header().Set("X-Oneapi-Request-Id", "req_edit-123")
		io.WriteString(w, `{"data":[{"b64_json":"AQID"}]}`)
	})
	var fields map[string]json.RawMessage
	if err := json.Unmarshal([]byte(imagePayload), &fields); err != nil {
		t.Fatal(err)
	}
	result, err := c.EditImage(context.Background(), fields, []byte(image), "png")
	if err != nil || result.RequestID != "req_edit-123" || string(result.ImageBytes()) != "\x01\x02\x03" {
		t.Fatalf("unexpected image edit result: %v (%v)", result, err)
	}
}

func TestImageEditReferencesPreservesOrderInOneRequest(t *testing.T) {
	var calls atomic.Int32
	c := testClient(t, func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		if err := r.ParseMultipartForm(1 << 20); err != nil {
			t.Error(err)
			return
		}
		parts := r.MultipartForm.File["image[]"]
		if len(parts) != 2 || r.FormValue("n") != "1" || r.FormValue("output_format") != "jpeg" {
			t.Errorf("unexpected files or form fields: %d", len(parts))
			return
		}
		for i, want := range []string{"one", "two"} {
			f, err := parts[i].Open()
			if err != nil {
				t.Error(err)
				return
			}
			data, err := io.ReadAll(f)
			f.Close()
			if err != nil || string(data) != want {
				t.Errorf("reference %d not preserved", i)
			}
		}
		w.Header().Set("X-Oneapi-Request-Id", "req_fixture-123")
		_, _ = io.WriteString(w, `{"data":[{"b64_json":"AQID"}]}`)
	})
	fields := map[string]json.RawMessage{"model": []byte(`"fixture"`), "n": []byte(`1`), "output_format": []byte(`"jpeg"`)}
	_, err := c.EditImageReferences(t.Context(), fields, []ImageEditReference{{Data: []byte("one"), Extension: "png"}, {Data: []byte("two"), Extension: "jpeg"}})
	if err != nil || calls.Load() != 1 {
		t.Fatalf("requests=%d error=%v", calls.Load(), err)
	}
}

func TestCreateImageResponseShapes(t *testing.T) {
	for _, tc := range []struct {
		name   string
		body   string
		status string
		inline string
		url    string
	}{
		{name: "inline", body: `{"data":[{"b64_json":"AQID"}]}`, inline: "\x01\x02\x03"},
		{name: "inline object", body: `{"data":{"b64_json":"AQID"}}`, inline: "\x01\x02\x03"},
		{name: "wrapped inline", body: `{"data":{"data":[{"b64_json":"AQID"}]}}`, inline: "\x01\x02\x03"},
		{name: "task", body: `{"task_id":"task_123","status":"queued","data":null}`, status: "queued"},
		{name: "task with ignored URL", body: `{"task_id":"task_123","status":"pending","url":"https://www.aicost.me/private-value"}`, status: "pending"},
		{name: "wrapped task", body: `{"data":{"task_id":"task_123","status":"processing"}}`, status: "processing"},
		{name: "failed task", body: `{"task_id":"task_123","status":"FAILURE"}`, status: "FAILURE"},
		{name: "generic id", body: `{"id":"task_123","status":"queued"}`},
		{name: "unsafe task id", body: `{"task_id":"task/123","status":"queued"}`},
		{name: "unknown status", body: `{"task_id":"task_123","status":"private-value"}`},
		{name: "mixed task and data", body: `{"task_id":"task_123","status":"processing","data":[{"b64_json":"AQID"}]}`},
		{name: "wrapped twice", body: `{"data":{"data":{"task_id":"task_123","status":"processing"}}}`},
		{name: "invalid base64", body: `{"data":[{"b64_json":"private-value"}]}`},
		{name: "url and base64", body: `{"data":[{"url":"https://www.aicost.me/img","b64_json":"AQID"}]}`, inline: "\x01\x02\x03", url: "https://www.aicost.me/img"},
		{name: "unsafe url and base64", body: `{"data":[{"url":"http://www.aicost.me/img","b64_json":"AQID"}]}`},
		{name: "url and invalid base64", body: `{"data":[{"url":"https://www.aicost.me/img","b64_json":"private-value"}]}`},
		{name: "multiple images", body: `{"data":[{"b64_json":"AQID"},{"b64_json":"AQID"}]}`},
		{name: "HTTP result", body: `{"data":[{"url":"http://www.aicost.me/img"}]}`},
		{name: "userinfo", body: `{"data":[{"url":"https://private-value@www.aicost.me/img"}]}`},
		{name: "fragment", body: `{"data":[{"url":"https://www.aicost.me/img#private-value"}]}`},
		{name: "error envelope", body: `{"error":{"message":"private-value"},"data":[{"b64_json":"AQID"}]}`},
		{name: "malformed", body: `{"private-value":`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			c := testClient(t, func(w http.ResponseWriter, r *http.Request) {
				w.Header().Set("X-Oneapi-Request-Id", "req_123")
				w.WriteHeader(http.StatusAccepted)
				io.WriteString(w, tc.body)
			})
			result, err := c.CreateImage(context.Background(), json.RawMessage(imagePayload))
			if result.RequestID != "req_123" || result.ResultReference() != tc.url || string(result.ImageBytes()) != tc.inline || result.Status != tc.status {
				t.Fatalf("unexpected parsed image result: %v (%v)", result, err)
			}
			if tc.status == "" && tc.inline == "" {
				if !errors.Is(err, ErrResponse) || result.TaskID != "" || strings.Contains(fmt.Sprint(err), "private-value") {
					t.Fatalf("unexpected or sensitive parse error: %v", err)
				}
			} else if err != nil || tc.status != "" && result.TaskID != "task_123" {
				t.Fatalf("valid image response rejected: %v", err)
			}
			if tc.inline != "" {
				image := result.ImageBytes()
				image[0] = 0
				if string(result.ImageBytes()) != tc.inline {
					t.Fatal("caller can mutate the stored inline result")
				}
			}
		})
	}
}

func TestCreateImageAcceptsInlineResponseAboveCatalogLimit(t *testing.T) {
	encoded := strings.Repeat("AQID", maxResponseBytes/4)
	c := testClient(t, func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("X-Oneapi-Request-Id", "req_large_image")
		io.WriteString(w, `{"data":[{"b64_json":"`+encoded+`"}]}`)
	})
	result, err := c.CreateImage(context.Background(), json.RawMessage(imagePayload))
	if err != nil || result.RequestID != "req_large_image" || len(result.ImageBytes()) != len(encoded)/4*3 {
		t.Fatalf("expected complete inline image, got request %q, %d bytes, error %v", result.RequestID, len(result.ImageBytes()), err)
	}
}

func TestCreateImagePreservesOnlyValidRequestID(t *testing.T) {
	for _, tc := range []struct {
		name   string
		ids    []string
		status int
		body   string
		length int
		id     string
		want   error
	}{
		{name: "unsuccessful", ids: []string{"req_123"}, status: http.StatusBadGateway, body: "private-value", id: "req_123", want: ErrStatus},
		{name: "declared oversize", ids: []string{"req_123"}, status: http.StatusOK, length: maxImageResponseBytes + 1, id: "req_123", want: ErrResponse},
		{name: "streamed oversize", ids: []string{"req_123"}, status: http.StatusOK, body: strings.Repeat("x", maxImageResponseBytes+1), id: "req_123", want: ErrResponse},
		{name: "truncated", ids: []string{"req_123"}, status: http.StatusOK, body: `{}`, length: 10, id: "req_123", want: ErrResponse},
		{name: "missing", status: http.StatusOK, body: `{"data":[{"b64_json":"AQID"}]}`, want: ErrResponse},
		{name: "duplicates", ids: []string{"req_123", "req_123"}, status: http.StatusOK, want: ErrResponse},
		{name: "comma separated", ids: []string{"req_123,req_456"}, status: http.StatusBadGateway, want: ErrStatus},
		{name: "bad characters", ids: []string{"private/value"}, status: http.StatusBadGateway, want: ErrStatus},
		{name: "overlong", ids: []string{strings.Repeat("x", maxImageIDBytes+1)}, status: http.StatusBadGateway, want: ErrStatus},
	} {
		t.Run(tc.name, func(t *testing.T) {
			c := testClient(t, func(w http.ResponseWriter, r *http.Request) {
				for _, id := range tc.ids {
					w.Header().Add("X-Oneapi-Request-Id", id)
				}
				if tc.length != 0 {
					w.Header().Set("Content-Length", fmt.Sprint(tc.length))
				}
				w.WriteHeader(tc.status)
				io.WriteString(w, tc.body)
			})
			result, err := c.CreateImage(context.Background(), json.RawMessage(imagePayload))
			if !errors.Is(err, tc.want) || result.RequestID != tc.id || strings.Contains(fmt.Sprint(err), "private-value") {
				t.Fatalf("unexpected request ID handling: %q, %v", result.RequestID, err)
			}
		})
	}
}

func TestGetImageResult(t *testing.T) {
	for _, tc := range []struct {
		body string
		want string
	}{
		{`{"task_id":"task_123","status":"pending","url":"https://www.aicost.me/private"}`, "pending"},
		{`{"data":{"task_id":"task_123","status":"SUCCESS"}}`, "SUCCESS"},
		{`{"data":{"data":{"data":{"task_id":"task_123","status":"FAILURE"}}}}`, "FAILURE"},
		{`{"data":{"data":{"data":{"data":{"task_id":"task_123","status":"pending"}}}}}`, ""},
		{`{"task_id":"other","status":"pending"}`, ""},
		{`{"id":"task_123","status":"pending"}`, ""},
		{`{"data":[{"b64_json":"AQID"}]}`, ""},
		{`{"task_id":"task_123","status":"pending","data":[{"b64_json":"AQID"}]}`, ""},
		{`{"task_id":"task_123","status":"unknown"}`, ""},
	} {
		var calls atomic.Int32
		c := testClient(t, func(w http.ResponseWriter, r *http.Request) {
			calls.Add(1)
			if r.Method != http.MethodGet || r.URL.RequestURI() != "/v1/images/generations/task_123" ||
				r.Header.Get("Authorization") != "Bearer test-secret" || r.Header.Get("Accept") != "application/json" || r.ContentLength != 0 {
				t.Error("unexpected image task query")
			}
			io.WriteString(w, tc.body)
		})
		for _, id := range []string{"", "../task_123", "task%2F123", "task?x=1", "task#123", "task\r\n123", "任务", strings.Repeat("x", 129)} {
			if _, err := c.GetImageResult(context.Background(), id); !errors.Is(err, ErrImageInput) {
				t.Fatalf("invalid task ID %q accepted: %v", id, err)
			}
		}
		got, err := c.GetImageResult(context.Background(), "task_123")
		if calls.Load() != 1 || got.ResultReference() != "" || got.ImageBytes() != nil {
			t.Fatalf("unexpected task query result: %v, %v, calls=%d", got, err, calls.Load())
		}
		if tc.want == "" {
			if !errors.Is(err, ErrResponse) || got.TaskID != "" || got.Status != "" {
				t.Fatalf("invalid task response accepted: %s, %v", tc.body, err)
			}
		} else if err != nil || got.TaskID != "task_123" || got.Status != tc.want {
			t.Fatalf("valid task response rejected: %s, %v", tc.body, err)
		}
	}
}

func TestAsyncImagePollAcceptsFullInlineMediaBudget(t *testing.T) {
	encoded := strings.Repeat("AQID", maxResponseBytes/4)
	c := testClient(t, func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet || r.URL.Path != "/v1/images/generations/task_large" {
			t.Errorf("unexpected poll: %s %s", r.Method, r.URL.Path)
		}
		_, _ = io.WriteString(w, `{"task_id":"task_large","status":"SUCCEEDED","data":[{"b64_json":"`+encoded+`"}]}`)
	})
	got, err := c.GetImageResult(t.Context(), "task_large")
	if err != nil || got.Status != "SUCCEEDED" || len(got.ImageBytes()) != len(encoded)/4*3 {
		t.Fatalf("async inline result: %s %d %v", got.Status, len(got.ImageBytes()), err)
	}
}

func TestGetCompletedImageResult(t *testing.T) {
	for _, fixture := range []struct {
		body, reference string
		inline          bool
	}{
		{body: `{"task_id":"task_123","status":"SUCCESS","url":"https://www.aicost.me/result.png"}`, reference: "https://www.aicost.me/result.png"},
		{body: `{"data":{"task_id":"task_123","status":"completed","data":[{"b64_json":"AQID"}]}}`, inline: true},
		{body: `{"task_id":"task_123","status":"succeeded","data":{"url":"https://www.aicost.me/result.png"}}`, reference: "https://www.aicost.me/result.png"},
	} {
		client := testClient(t, func(w http.ResponseWriter, _ *http.Request) { io.WriteString(w, fixture.body) })
		got, err := client.GetImageResult(t.Context(), "task_123")
		if err != nil || got.TaskID != "task_123" || got.ResultReference() != fixture.reference || (len(got.ImageBytes()) != 0) != fixture.inline {
			t.Fatalf("completed result not preserved: status=%q error=%v", got.Status, err)
		}
	}
}

func TestCreateImageDoesNotFollowRedirectsOrReplay(t *testing.T) {
	dest := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		t.Error("image request followed redirect")
	}))
	defer dest.Close()
	var calls atomic.Int32
	c := testClient(t, func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		w.Header().Set("X-Oneapi-Request-Id", "req_123")
		w.Header().Set("Location", dest.URL)
		w.WriteHeader(http.StatusTemporaryRedirect)
	})
	for _, payload := range []string{"", "[]", "invalid", strings.Repeat("x", maxImageRequestBytes+1)} {
		if _, err := c.CreateImage(context.Background(), json.RawMessage(payload)); !errors.Is(err, ErrImageInput) {
			t.Fatalf("invalid payload accepted: %v", err)
		}
	}
	result, err := c.CreateImage(context.Background(), json.RawMessage(imagePayload))
	if result.RequestID != "req_123" || !errors.Is(err, ErrStatus) || calls.Load() != 1 {
		t.Fatalf("unexpected redirect result: %v, %v (calls=%d)", result, err, calls.Load())
	}

	c = testClient(t, func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		io.Copy(io.Discard, r.Body)
		conn, _, err := w.(http.Hijacker).Hijack()
		if err != nil {
			t.Error(err)
			return
		}
		conn.Close()
	})
	result, err = c.CreateImage(context.Background(), json.RawMessage(imagePayload))
	if !errors.Is(err, ErrTransport) || result.RequestID != "" || calls.Load() != 2 {
		t.Fatalf("unexpected result after interrupted submission: %v, %v (calls=%d)", result, err, calls.Load())
	}
}

func TestImageEditHostedURLUsesJSONEditsWithoutPaidRetry(t *testing.T) {
	var calls atomic.Int32
	c := testClient(t, func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		if r.URL.Path != "/v1/images/edits" || r.Header.Get("Content-Type") != "application/json" {
			t.Error("wrong edit protocol")
		}
		var body map[string]json.RawMessage
		if json.NewDecoder(r.Body).Decode(&body) != nil || string(body["image"]) != `"https://assets.example.com/input?signature=secret"` {
			t.Error("hosted reference changed")
		}
		w.WriteHeader(http.StatusBadRequest)
		io.WriteString(w, `{"error":{"message":"unsupported upstream input"}}`)
	})
	body := map[string]json.RawMessage{"model": json.RawMessage(`"reviewed-model"`), "image": json.RawMessage(`"https://assets.example.com/input?signature=secret"`)}
	_, err := c.EditImageByURL(context.Background(), body)
	if err == nil || calls.Load() != 1 {
		t.Fatalf("paid retry or missing error: calls=%d", calls.Load())
	}
}
