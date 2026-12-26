package httpapi

import (
	"context"
	"net/http"
	"net/http/httptest"
	"net/url"
	"path/filepath"
	"strings"
	"testing"

	"ai-drama-studio-server/internal/tempassets"
	"github.com/gin-gonic/gin"
)

func TestGeneratedResultDownloadAndRange(t *testing.T) {
	store, err := tempassets.New(tempassets.Config{Dir: filepath.Join(t.TempDir(), "assets"), PublicOrigin: "https://example.com", Secret: []byte(strings.Repeat("s", 32))})
	if err != nil {
		t.Fatal(err)
	}
	results, err := store.NewResultStore()
	if err != nil {
		t.Fatal(err)
	}
	files, err := results.PutBatch(context.Background(), "11111111-1111-1111-1111-111111111111", "22222222-2222-2222-2222-222222222222", []tempassets.Upload{{Field: "result", MIME: "video/mp4", Data: []byte("0123456789")}})
	if err != nil {
		t.Fatal(err)
	}
	router := gin.New()
	registerTemporaryAssetRoutes(router, results, tempassets.ResultPath)
	u, err := url.Parse(files[0].URL)
	if err != nil {
		t.Fatal(err)
	}
	q := u.Query()
	q.Set("download", "1")
	u.RawQuery = q.Encode()
	req := httptest.NewRequest(http.MethodGet, u.String(), nil)
	req.Header.Set("Range", "bytes=2-5")
	res := httptest.NewRecorder()
	router.ServeHTTP(res, req)
	if res.Code != http.StatusPartialContent || res.Body.String() != "2345" || !strings.HasPrefix(res.Header().Get("Content-Disposition"), "attachment") {
		t.Fatalf("unexpected range response %d %q", res.Code, res.Body.String())
	}
	q.Set("signature", "invalid")
	u.RawQuery = q.Encode()
	res = httptest.NewRecorder()
	router.ServeHTTP(res, httptest.NewRequest(http.MethodGet, u.String(), nil))
	if res.Code != http.StatusNotFound {
		t.Fatalf("invalid signature: %d", res.Code)
	}
}
