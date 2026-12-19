package httpapi

import (
	"bytes"
	"fmt"
	"image/png"
	"net/http"
	"net/http/httptest"
	"strconv"
	"testing"

	"github.com/gin-gonic/gin"
)

func TestModelTestFixturesPublicGetAndHead(t *testing.T) {
	router := gin.New()
	RegisterModelTestFixtureRoutes(router)
	for _, tc := range []struct {
		name        string
		path        string
		contentType string
	}{
		{"image", ModelTestImageFixturePath, "image/png"},
		{"video", ModelTestVideoFixturePath, "video/mp4"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			get := httptest.NewRecorder()
			router.ServeHTTP(get, httptest.NewRequest(http.MethodGet, tc.path, nil))
			if get.Code != http.StatusOK || get.Body.Len() == 0 {
				t.Fatalf("GET status = %d, body length = %d", get.Code, get.Body.Len())
			}
			head := httptest.NewRecorder()
			router.ServeHTTP(head, httptest.NewRequest(http.MethodHead, tc.path, nil))
			if head.Code != http.StatusOK || head.Body.Len() != 0 {
				t.Fatalf("HEAD status = %d, body length = %d", head.Code, head.Body.Len())
			}
			for _, response := range []*httptest.ResponseRecorder{get, head} {
				if actual := response.Header().Get("Content-Type"); actual != tc.contentType {
					t.Errorf("Content-Type = %q, want %q", actual, tc.contentType)
				}
				if actual := response.Header().Get("Content-Length"); actual != strconv.Itoa(get.Body.Len()) {
					t.Errorf("Content-Length = %q, want %d", actual, get.Body.Len())
				}
				if actual := response.Header().Get("X-Content-Type-Options"); actual != "nosniff" {
					t.Errorf("X-Content-Type-Options = %q, want nosniff", actual)
				}
				if actual := response.Header().Get("Set-Cookie"); actual != "" {
					t.Errorf("fixture unexpectedly issued a cookie")
				}
			}
			if tc.name == "image" {
				image, err := png.Decode(get.Body)
				if err != nil {
					t.Fatal(err)
				}
				if bounds := image.Bounds(); bounds.Dx() != 864 || bounds.Dy() != 486 {
					t.Errorf("unexpected image bounds: %v", bounds)
				}
			} else if data := get.Body.Bytes(); len(data) < 12 || string(data[4:8]) != "ftyp" || !bytes.Contains(data, []byte("avc1")) {
				t.Error("expected MP4 with H.264 codec")
			}
		})
	}
}

func TestModelTestFixturesVideoRange(t *testing.T) {
	router := gin.New()
	RegisterModelTestFixtureRoutes(router)
	req := httptest.NewRequest(http.MethodGet, ModelTestVideoFixturePath, nil)
	req.Header.Set("Range", "bytes=0-11")
	response := httptest.NewRecorder()
	router.ServeHTTP(response, req)
	if response.Code != http.StatusPartialContent {
		t.Fatalf("range status = %d, want 206", response.Code)
	}
	if actual := response.Header().Get("Content-Range"); actual != fmt.Sprintf("bytes 0-11/%d", len(modelTestVideoFixture)) {
		t.Errorf("Content-Range = %q", actual)
	}
	if !bytes.Equal(response.Body.Bytes(), modelTestVideoFixture[:12]) {
		t.Error("wrong content in requested range")
	}
}

func TestModelTestFixturesDoNotBrowseOrWrite(t *testing.T) {
	router := gin.New()
	RegisterModelTestFixtureRoutes(router)
	for _, path := range []string{
		"/model-test-fixtures",
		"/model-test-fixtures/",
		"/model-test-fixtures/nonexistent.png",
		"/model-test-fixtures/%2e%2e/go.mod",
	} {
		response := httptest.NewRecorder()
		router.ServeHTTP(response, httptest.NewRequest(http.MethodGet, path, nil))
		if response.Code != http.StatusNotFound {
			t.Errorf("GET %s = %d, want 404", path, response.Code)
		}
	}
	for _, path := range []string{ModelTestImageFixturePath, ModelTestVideoFixturePath} {
		response := httptest.NewRecorder()
		router.ServeHTTP(response, httptest.NewRequest(http.MethodPost, path, nil))
		if response.Code != http.StatusNotFound && response.Code != http.StatusMethodNotAllowed {
			t.Errorf("POST %s = %d, want 404 or 405", path, response.Code)
		}
	}
}
