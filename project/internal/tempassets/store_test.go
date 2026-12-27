package tempassets

import (
	"bytes"
	"context"
	"errors"
	"io"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"
)

func TestResultStoreAllowsLargerGeneratedVideos(t *testing.T) {
	inputs, err := New(configForTest(t))
	if err != nil {
		t.Fatal(err)
	}
	results, err := inputs.NewResultStore()
	if err != nil {
		t.Fatal(err)
	}
	if inputs.cfg.MaxFileBytes != 100<<20 || results.cfg.MaxFileBytes < 128<<20 {
		t.Fatalf("unexpected input/result limits %d/%d", inputs.cfg.MaxFileBytes, results.cfg.MaxFileBytes)
	}
}

const owner = "11111111-1111-4111-8111-111111111111"
const job = "22222222-2222-4222-8222-222222222222"

func TestResourceOriginAndExistingSignedResult(t *testing.T) {
	cfg := configForTest(t)
	cfg.PublicOrigin = "https://static.yuchuangworks.com"
	inputs, err := New(cfg)
	if err != nil {
		t.Fatal(err)
	}
	if inputs.PublicOrigin() != cfg.PublicOrigin || (*Store)(nil).PublicOrigin() != "" {
		t.Fatal("unexpected resource origin")
	}
	results, err := inputs.NewResultStore()
	if err != nil {
		t.Fatal(err)
	}
	assets, err := results.PutBatch(context.Background(), owner, job, []Upload{{"video", "video/mp4", []byte("video-bytes")}})
	if err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(assets[0].URL, cfg.PublicOrigin+ResultPath) {
		t.Fatal("new result has wrong origin")
	}
	for _, origin := range []string{cfg.PublicOrigin, "https://api.yuchuangworks.com"} {
		link := strings.Replace(assets[0].URL, cfg.PublicOrigin, origin, 1)
		data, mime, err := results.ReadResult(link)
		if err != nil || mime != "video/mp4" || string(data) != "video-bytes" {
			t.Fatalf("signed result failed: %v", err)
		}
	}
	if _, _, err := results.ReadResult(strings.Replace(assets[0].URL, cfg.PublicOrigin, "https://evil.example.org", 1)); err == nil {
		t.Fatal("untrusted origin accepted")
	}
}

func configForTest(t *testing.T) Config {
	t.Helper()
	return Config{Dir: filepath.Join(t.TempDir(), "assets"), PublicOrigin: "https://assets.example.com", Secret: bytes.Repeat([]byte("s"), 32), TTL: time.Hour, Grace: time.Minute}
}
func openAsset(s *Store, a Asset) ([]byte, error) {
	u, _ := url.Parse(a.URL)
	q := u.Query()
	f, _, err := s.Open(a.ID, q.Get("expires"), q.Get("signature"))
	if err != nil {
		return nil, err
	}
	defer f.Close()
	return io.ReadAll(f)
}
func TestSignedAssetCanBeReadAfterRestartWithoutExposingOwner(t *testing.T) {
	cfg := configForTest(t)
	s, err := New(cfg)
	if err != nil {
		t.Fatal(err)
	}
	files, err := s.PutBatch(context.Background(), owner, job, []Upload{{"images", "image/png", []byte("input-bytes")}})
	if err != nil {
		t.Fatal(err)
	}
	a := files[0]
	if strings.Contains(a.URL, owner) || strings.Contains(a.URL, job) {
		t.Fatal("identity in public URL")
	}
	restarted, err := New(cfg)
	if err != nil {
		t.Fatal(err)
	}
	data, err := openAsset(restarted, a)
	if err != nil || string(data) != "input-bytes" {
		t.Fatalf("%s %v", data, err)
	}
	u, _ := url.Parse(a.URL)
	q := u.Query()
	if _, _, err = s.Open(a.ID, q.Get("expires"), strings.Repeat("0", 64)); !errors.Is(err, ErrNotFound) {
		t.Fatal("tampered URL accepted")
	}
	if _, _, err = s.Open("../secret", q.Get("expires"), q.Get("signature")); !errors.Is(err, ErrNotFound) {
		t.Fatal("path accepted")
	}
	info, _ := os.Stat(filepath.Join(cfg.Dir, a.ID+".bin"))
	if info.Mode().Perm() != 0600 {
		t.Fatal("nonprivate file")
	}
}
func TestPendingTerminalGraceAndHardExpiry(t *testing.T) {
	cfg := configForTest(t)
	s, _ := New(cfg)
	now := time.Now().Truncate(time.Second)
	s.now = func() time.Time { return now }
	files, err := s.PutBatch(context.Background(), owner, job, []Upload{{"videos", "video/mp4", []byte("video")}})
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	status := "running"
	state := func(context.Context, string) (string, error) { return status, nil }
	now = now.Add(5 * time.Minute)
	if n, err := s.Sweep(ctx, state); n != 0 || err != nil {
		t.Fatalf("%d %v", n, err)
	}
	status = "missing"
	if n, err := s.Sweep(ctx, state); n != 0 || err != nil {
		t.Fatalf("missing job prematurely removed assets: %d %v", n, err)
	}
	now = now.Add(2 * time.Minute)
	if _, err = openAsset(s, files[0]); err != nil {
		t.Fatal("an accepted probe without a generation job was treated as terminal")
	}
	status = "succeeded"
	if _, err = s.Sweep(ctx, state); err != nil {
		t.Fatal(err)
	}
	if _, err = openAsset(s, files[0]); err != nil {
		t.Fatal("deleted immediately after task completion")
	}
	restarted, _ := New(cfg)
	restarted.now = func() time.Time { return now }
	now = now.Add(61 * time.Second)
	if _, err = openAsset(restarted, files[0]); !errors.Is(err, ErrNotFound) {
		t.Fatal("grace deadline was reset after restart")
	}
	if n, err := restarted.Sweep(ctx, state); n != 1 || err != nil {
		t.Fatalf("%d %v", n, err)
	}
	more, err := s.PutBatch(ctx, owner, job, []Upload{{"audios", "audio/mpeg", []byte("audio")}})
	if err != nil {
		t.Fatal(err)
	}
	now = now.Add(time.Hour + time.Second)
	brokenDB := func(context.Context, string) (string, error) { return "", ErrUnavailable }
	if n, err := s.Sweep(ctx, brokenDB); n != 1 || err != nil {
		t.Fatalf("hard expiry failed %d %v", n, err)
	}
	if _, err = openAsset(s, more[0]); err == nil {
		t.Fatal("expired file available")
	}
}
func TestQuotaIsAtomicAcrossStoreInstances(t *testing.T) {
	cfg := configForTest(t)
	cfg.MaxFileBytes = 4
	cfg.MaxUserBytes = 4
	cfg.MaxTotalBytes = 4
	s1, _ := New(cfg)
	s2, _ := New(cfg)
	var wg sync.WaitGroup
	results := make(chan error, 2)
	for _, s := range []*Store{s1, s2} {
		wg.Add(1)
		go func(s *Store) {
			defer wg.Done()
			_, err := s.PutBatch(context.Background(), owner, job, []Upload{{"images", "image/png", []byte("data")}})
			results <- err
		}(s)
	}
	wg.Wait()
	close(results)
	ok, quota := 0, 0
	for err := range results {
		if err == nil {
			ok++
		} else if errors.Is(err, ErrQuota) {
			quota++
		} else {
			t.Fatal(err)
		}
	}
	if ok != 1 || quota != 1 {
		t.Fatalf("%d %d", ok, quota)
	}
}
func TestDiscardAndConfiguration(t *testing.T) {
	cfg := configForTest(t)
	if _, err := New(Config{Dir: cfg.Dir, PublicOrigin: "http://localhost", Secret: cfg.Secret}); err == nil {
		t.Fatal("inaccessible origin accepted")
	}
	s, _ := New(cfg)
	files, err := s.PutBatch(context.Background(), owner, job, []Upload{{"images", "image/png", []byte("a")}, {"images", "text/html", []byte("script")}})
	if err == nil || len(files) != 0 {
		t.Fatal("invalid batch partially accepted")
	}
	all, _ := s.manifests()
	if len(all) != 0 {
		t.Fatal("invalid batch left files")
	}
	files, err = s.PutBatch(context.Background(), owner, job, []Upload{{"images", "image/png", []byte("data")}})
	if err != nil {
		t.Fatal(err)
	}
	if err = s.Discard(context.Background(), []string{files[0].ID}); err != nil {
		t.Fatal(err)
	}
	if _, err = openAsset(s, files[0]); err == nil {
		t.Fatal("rollback file still available")
	}
	if store, err := FromEnv(func(string) string { return "" }); store != nil || err != nil {
		t.Fatal("optional feature must stay disabled")
	}
}
func TestRootDoesNotServeEscapingSymlink(t *testing.T) {
	cfg := configForTest(t)
	s, _ := New(cfg)
	files, err := s.PutBatch(context.Background(), owner, job, []Upload{{"images", "image/png", []byte("data")}})
	if err != nil {
		t.Fatal(err)
	}
	external := filepath.Join(t.TempDir(), "private")
	if os.WriteFile(external, []byte("data"), 0600) != nil {
		t.Fatal("fixture")
	}
	path := filepath.Join(cfg.Dir, files[0].ID+".bin")
	_ = os.Remove(path)
	if err = os.Symlink(external, path); err != nil {
		t.Skip("symlink unavailable")
	}
	if _, err = openAsset(s, files[0]); err == nil {
		t.Fatal("served a file outside hosting root")
	}
}

func TestGeneratedResultsRetainUntilExpiryAndUseSeparateSignatures(t *testing.T) {
	inputs, err := New(configForTest(t))
	if err != nil {
		t.Fatal(err)
	}
	results, err := inputs.NewResultStore()
	if err != nil {
		t.Fatal(err)
	}
	now := time.Now().Truncate(time.Second)
	results.now = func() time.Time { return now }
	files, err := results.PutBatch(context.Background(), owner, job, []Upload{{Field: "image", MIME: "image/png", Data: []byte("image-data")}})
	if err != nil {
		t.Fatal(err)
	}
	link := files[0]
	if cached, err := results.ResultForJob(t.Context(), owner, job, "image/png"); err != nil || cached.URL != link.URL {
		t.Fatal("owned result not found", err)
	}
	if _, err := results.ResultForJob(t.Context(), job, owner, "image/png"); !errors.Is(err, ErrNotFound) {
		t.Fatal("cross-owner result lookup accepted", err)
	}
	if !strings.Contains(link.URL, ResultPath) || link.ExpiresAt.Sub(now) != time.Hour {
		t.Fatal("incorrect result link or retention")
	}
	data, typ, err := results.ReadResult(link.URL)
	if err != nil || string(data) != "image-data" || typ != "image/png" {
		t.Fatal("cannot read result", err)
	}
	u, _ := url.Parse(link.URL)
	q := u.Query()
	if _, _, err = inputs.Open(link.ID, q.Get("expires"), q.Get("signature")); !errors.Is(err, ErrNotFound) {
		t.Fatal("result signature accepted for input")
	}
	now = now.Add(time.Minute)
	n, err := results.Sweep(context.Background(), func(context.Context, string) (string, error) { return "succeeded", nil })
	if n != 0 || err != nil {
		t.Fatal("result removed at job completion", err)
	}
	now = now.Add(59 * time.Minute)
	if _, err := results.ResultForJob(t.Context(), owner, job, "image/png"); !errors.Is(err, ErrNotFound) {
		t.Fatal("expired result lookup accepted", err)
	}
	if _, _, err := results.ReadResult(link.URL); !errors.Is(err, ErrNotFound) {
		t.Fatal("expired result readable")
	}
	n, err = results.Sweep(context.Background(), nil)
	if n != 1 || err != nil {
		t.Fatal("expired result not removed", err)
	}
}
