package httpapi

import (
	"bytes"
	"encoding/json"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestHealthAndUnknownRoute(t *testing.T) {
	var logs bytes.Buffer
	handler := NewRouter(slog.New(slog.NewJSONHandler(&logs, nil)))
	for _, tc := range []struct {
		path, wantBody string
		status         int
	}{
		{"/healthz", `{"status":"ok"}`, http.StatusOK},
		{"/private?token=DO_NOT_LOG", `{"error":{"code":"NOT_FOUND","message":"资源不存在"}}`, http.StatusNotFound},
	} {
		recorder := httptest.NewRecorder()
		request := httptest.NewRequest(http.MethodGet, tc.path, nil)
		request.Header.Set("Authorization", "Bearer DO_NOT_LOG")
		handler.ServeHTTP(recorder, request)
		if recorder.Code != tc.status || strings.TrimSpace(recorder.Body.String()) != tc.wantBody {
			t.Fatalf("GET %s: status=%d body=%q", tc.path, recorder.Code, recorder.Body.String())
		}
		if recorder.Header().Get("Content-Type") != "application/json; charset=utf-8" {
			t.Fatalf("unexpected content type: %q", recorder.Header().Get("Content-Type"))
		}
	}
	if strings.Contains(logs.String(), "DO_NOT_LOG") || strings.Contains(logs.String(), "/private") {
		t.Fatalf("logs contain sensitive URL or credential: %s", logs.String())
	}
	for _, line := range strings.Split(strings.TrimSpace(logs.String()), "\n") {
		var fields map[string]any
		if err := json.Unmarshal([]byte(line), &fields); err != nil {
			t.Fatal(err)
		}
		if fields["msg"] != "http request" || fields["status"] == nil {
			t.Fatalf("incomplete access log: %v", fields)
		}
	}
}
