package httpapi

import (
	"bytes"
	"context"
	"net/http/httptest"
	"net/url"
	"path/filepath"
	"strings"
	"testing"

	"ai-drama-studio-server/internal/tempassets"
	"github.com/gin-gonic/gin"
)

func TestTemporaryInputSupportsSignedGetHeadAndRange(t *testing.T) {
	store, err := tempassets.New(tempassets.Config{Dir: filepath.Join(t.TempDir(), "assets"), PublicOrigin: "https://assets.example.com", Secret: bytes.Repeat([]byte("k"), 32)})
	if err != nil {
		t.Fatal(err)
	}
	assets, err := store.PutBatch(context.Background(), "11111111-1111-4111-8111-111111111111", "22222222-2222-4222-8222-222222222222", []tempassets.Upload{{Field: "videos", MIME: "video/mp4", Data: []byte("0123456789")}})
	if err != nil {
		t.Fatal(err)
	}
	u, _ := url.Parse(assets[0].URL)
	r := gin.New()
	registerTemporaryAssetRoutes(r, store, tempassets.PublicPath)
	for _, method := range []string{"GET", "HEAD"} {
		rec := httptest.NewRecorder()
		r.ServeHTTP(rec, httptest.NewRequest(method, u.RequestURI(), nil))
		if rec.Code != 200 || rec.Header().Get("Content-Type") != "video/mp4" || rec.Header().Get("Cache-Control") != "private, no-store" {
			t.Fatalf("%s %d %v", method, rec.Code, rec.Header())
		}
		if method == "HEAD" && rec.Body.Len() != 0 {
			t.Fatal("HEAD served body")
		}
	}
	req := httptest.NewRequest("GET", u.RequestURI(), nil)
	req.Header.Set("Range", "bytes=2-5")
	rec := httptest.NewRecorder()
	r.ServeHTTP(rec, req)
	if rec.Code != 206 || rec.Body.String() != "2345" {
		t.Fatalf("%d %s", rec.Code, rec.Body.String())
	}
	for _, path := range []string{u.Path, u.RequestURI() + "&signature=second", strings.Replace(u.RequestURI(), "signature=", "signature=0", 1)} {
		rec = httptest.NewRecorder()
		r.ServeHTTP(rec, httptest.NewRequest("GET", path, nil))
		if rec.Code != 404 {
			t.Fatalf("invalid signature accepted %d", rec.Code)
		}
	}
	if err = store.Discard(context.Background(), []string{assets[0].ID}); err != nil {
		t.Fatal(err)
	}
	rec = httptest.NewRecorder()
	r.ServeHTTP(rec, httptest.NewRequest("GET", u.RequestURI(), nil))
	if rec.Code != 404 {
		t.Fatal("deleted file was served")
	}
}

func TestGeneratedResultDownloadDisposition(t *testing.T) {
	inputs, err := tempassets.New(tempassets.Config{Dir: filepath.Join(t.TempDir(), "assets"), PublicOrigin: "https://assets.example.com", Secret: bytes.Repeat([]byte("k"), 32)})
	if err != nil {
		t.Fatal(err)
	}
	store, err := inputs.NewResultStore()
	if err != nil {
		t.Fatal(err)
	}
	assets, err := store.PutBatch(t.Context(), "11111111-1111-4111-8111-111111111111", "22222222-2222-4222-8222-222222222222", []tempassets.Upload{{Field: "video", MIME: "video/mp4", Data: []byte("video")}})
	if err != nil {
		t.Fatal(err)
	}
	u, _ := url.Parse(assets[0].URL)
	r := gin.New()
	registerTemporaryAssetRoutes(r, store, tempassets.ResultPath)
	rec := httptest.NewRecorder()
	r.ServeHTTP(rec, httptest.NewRequest("GET", u.RequestURI()+"&download=1", nil))
	if rec.Code != 200 || !strings.Contains(rec.Header().Get("Content-Disposition"), "attachment") || !strings.Contains(rec.Header().Get("Content-Disposition"), ".mp4") {
		t.Fatalf("download response: %d %v", rec.Code, rec.Header())
	}
	rec = httptest.NewRecorder()
	r.ServeHTTP(rec, httptest.NewRequest("GET", u.RequestURI()+"&download=1&download=1", nil))
	if rec.Code != 404 {
		t.Fatal("duplicate download option accepted")
	}
}
