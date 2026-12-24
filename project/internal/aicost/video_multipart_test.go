package aicost

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"testing"
	"testing/iotest"
)

func TestCreateVideoMultipartTracked(t *testing.T) {
	type formPart struct{ field, filename, contentType, body string }
	c := testClient(t, func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost || r.URL.RequestURI() != "/v1/videos" || r.ContentLength <= 0 ||
			r.Header.Get("Authorization") != "Bearer test-secret" || r.Header.Get("Accept") != "application/json" {
			t.Errorf("incorrect method, path, or headers: %s %s", r.Method, r.URL.RequestURI())
		}
		reader, err := r.MultipartReader()
		if err != nil {
			t.Error(err)
			return
		}
		var got []formPart
		for {
			part, err := reader.NextPart()
			if err == io.EOF {
				break
			}
			if err != nil {
				t.Error(err)
				return
			}
			body, err := io.ReadAll(part)
			if err != nil {
				t.Error(err)
				return
			}
			got = append(got, formPart{part.FormName(), part.FileName(), part.Header.Get("Content-Type"), string(body)})
		}
		want := []formPart{
			{"model", "", "", "video"},
			{"prompt", "", "", "hello\nworld"},
			{"duration", "", "", "3.0e+1"},
			{"audio", "", "", "true"},
			{"watermark", "", "", "false"},
			{"images[]", "", "", "https://example.invalid/a?x=1"},
			{"images[]", "", "", "https://example.invalid/b"},
			{"images[]", `图 "1".png`, "image/png", "\x00\xffpng"},
			{"images[]", "ref.jpg", "image/jpeg", "jpeg"},
		}
		if !reflect.DeepEqual(got, want) {
			t.Errorf("form parts: got %#v, want %#v", got, want)
		}
		w.Header().Set("X-Oneapi-Request-Id", "request_1")
		w.WriteHeader(http.StatusAccepted)
		fmt.Fprint(w, `{"id":"task_1","status":"queued"}`)
	})
	payload := []byte(`{"model":"video","prompt":"hello\nworld","duration":3.0e+1,"audio":true,"watermark":false,"images[]":["https://example.invalid/a?x=1","https://example.invalid/b"],"empty":[]}`)
	result, err := c.CreateVideoMultipartTracked(context.Background(), payload, []VideoUpload{
		{Field: "images[]", Filename: `图 "1".png`, ContentType: "image/png", Data: []byte("\x00\xffpng")},
		{Field: "images[]", Filename: "ref.jpg", ContentType: "image/jpeg", Data: []byte("jpeg")},
	})
	if err != nil || !reflect.DeepEqual(result, VideoResult{RequestID: "request_1", TaskID: "task_1", Status: "queued"}) {
		t.Fatalf("result: %+v, %v", result, err)
	}
}

func TestCreateVideoMultipartRejectsInvalidInputBeforeRequest(t *testing.T) {
	c := testClient(t, func(http.ResponseWriter, *http.Request) { t.Error("unexpected request") })
	for _, payload := range []string{
		`[]`, `{"x":null}`, `{"x":{}}`, `{"x":[null]}`, `{"x":[2]}`, `{"x":[true]}`, `{"x":[[]]}`, `{"x":[{}]}`,
		`{"x":"first","x":"last"}`, `{"x\r\n":"bad"}`, `{"too":"` + strings.Repeat("x", maxVideoRequestBytes) + `"}`,
		`{"too":[` + strings.Repeat(`"",`, MaxVideoMultipartParts) + `""]}`,
	} {
		if _, err := c.CreateVideoMultipartTracked(context.Background(), []byte(payload), nil); err != ErrVideoInput {
			t.Errorf("malformed payload accepted: %v", err)
		}
	}
	large := make([]byte, maxVideoUploadBytes)
	for _, files := range [][]VideoUpload{
		{{Field: "x", Filename: "a.png", ContentType: "image/png", Data: nil}},
		{{Field: "x\n", Filename: "a.png", ContentType: "image/png", Data: []byte("x")}},
		{{Field: "x", Filename: "x/a.png", ContentType: "image/png", Data: []byte("x")}},
		{{Field: "x", Filename: "a.png", ContentType: "image/png\r\nX-Header: injected", Data: []byte("x")}},
		{{Field: "x", Filename: "a.png", ContentType: "broken", Data: []byte("x")}},
		{{Field: "x", Filename: "a.png", ContentType: "image/png", Data: large}, {Field: "x", Filename: "b.png", ContentType: "image/png", Data: []byte("x")}},
	} {
		if _, err := c.CreateVideoMultipartTracked(context.Background(), []byte(`{}`), files); err != ErrVideoInput {
			t.Errorf("malformed files accepted: %v", err)
		}
	}
}

func TestCreateVideoMultipartResponseGuards(t *testing.T) {
	outside := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) { t.Error("redirect followed") }))
	defer outside.Close()
	for _, tc := range []struct {
		name, requestID, body string
		status                int
		wantErr               error
		want                  VideoResult
	}{
		{"redirect", "req_1", "", http.StatusTemporaryRedirect, ErrStatus, VideoResult{RequestID: "req_1"}},
		{"large", "req_1", strings.Repeat("x", maxResponseBytes+1), http.StatusOK, ErrResponse, VideoResult{RequestID: "req_1"}},
		{"invalid", "req_1", `{"id":"bad/id","status":"queued"}`, http.StatusOK, ErrResponse, VideoResult{RequestID: "req_1"}},
		{"missing request ID", "", `{"id":"task_1","status":"queued"}`, http.StatusOK, ErrResponse, VideoResult{TaskID: "task_1", Status: "queued"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			c := testClient(t, func(w http.ResponseWriter, r *http.Request) {
				if _, err := io.Copy(io.Discard, r.Body); err != nil {
					t.Error(err)
				}
				if tc.requestID != "" {
					w.Header().Set("X-Oneapi-Request-Id", tc.requestID)
				}
				if tc.status == http.StatusTemporaryRedirect {
					w.Header().Set("Location", outside.URL)
				}
				w.WriteHeader(tc.status)
				if tc.name == "large" {
					w.(http.Flusher).Flush() // exercise the streaming limit
				}
				fmt.Fprint(w, tc.body)
			})
			got, err := c.CreateVideoMultipartTracked(context.Background(), []byte(`{"model":"video"}`), nil)
			if !reflect.DeepEqual(got, tc.want) || !errors.Is(err, tc.wantErr) {
				t.Errorf("got %+v, %v; want %+v, %v", got, err, tc.want, tc.wantErr)
			}
			if tc.wantErr == ErrStatus {
				var status HTTPStatusError
				if !errors.As(err, &status) || int(status) != tc.status {
					t.Errorf("missing numeric status: %v", err)
				}
			}
		})
	}
}

type videoMultipartRoundTripFunc func(*http.Request) (*http.Response, error)

func (fn videoMultipartRoundTripFunc) RoundTrip(r *http.Request) (*http.Response, error) {
	return fn(r)
}

func TestCreateVideoMultipartNotReplayable(t *testing.T) {
	c, err := NewClient("test-secret")
	if err != nil {
		t.Fatal(err)
	}
	requests := 0
	c.http.Transport = videoMultipartRoundTripFunc(func(r *http.Request) (*http.Response, error) {
		requests++
		if r.GetBody != nil || r.ContentLength <= 0 || len(r.Header.Values("Idempotency-Key")) != 0 {
			t.Error("multipart POST is replayable")
		}
		defer r.Body.Close()
		return nil, iotest.ErrTimeout
	})
	if _, err := c.CreateVideoMultipartTracked(context.Background(), []byte(`{"model":"video"}`), nil); err != ErrTransport || requests != 1 {
		t.Fatalf("unknown outcome: %v; requests=%d", err, requests)
	}
}
