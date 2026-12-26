package httpapi

import (
	"net/http"
	"net/http/httptest"
	"os"
	"testing"
	"time"

	"ai-drama-studio-server/internal/clientreleases"
	"github.com/gin-gonic/gin"
)

func TestClientReleaseRangeResume(t *testing.T) {
	gin.SetMode(gin.TestMode)
	file, err := os.CreateTemp(t.TempDir(), "release")
	if err != nil {
		t.Fatal(err)
	}
	defer file.Close()
	if _, err = file.WriteString("0123456789"); err != nil {
		t.Fatal(err)
	}
	release := clientreleases.Release{Filename: "app.zip", SHA256: "abc", CreatedAt: time.Unix(1700000000, 0)}
	router := gin.New()
	router.GET("/download", func(c *gin.Context) { serveClientRelease(c, release, file) })
	for _, tc := range []struct {
		ifRange string
		status  int
		body    string
	}{
		{`"sha256-abc"`, http.StatusPartialContent, "456789"},
		{`"sha256-other"`, http.StatusOK, "0123456789"},
	} {
		req := httptest.NewRequest(http.MethodGet, "/download", nil)
		req.Header.Set("Range", "bytes=4-")
		req.Header.Set("If-Range", tc.ifRange)
		res := httptest.NewRecorder()
		router.ServeHTTP(res, req)
		if res.Code != tc.status || res.Body.String() != tc.body || res.Header().Get("Accept-Ranges") != "bytes" {
			t.Fatalf("status=%d body=%q headers=%v", res.Code, res.Body.String(), res.Header())
		}
	}
}
