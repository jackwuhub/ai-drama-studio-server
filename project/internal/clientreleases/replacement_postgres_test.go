package clientreleases

import (
	"bytes"
	"context"
	"errors"
	"os"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"ai-drama-studio-server/internal/testdb"
	"github.com/jackc/pgx/v5/pgxpool"
)

func TestSingleReleaseReplacementPostgres(t *testing.T) {
	url := os.Getenv("CLIENT_RELEASE_TEST_DATABASE_URL")
	if url == "" {
		t.Skip("CLIENT_RELEASE_TEST_DATABASE_URL not configured")
	}
	if err := testdb.Validate(url); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(t.Context(), 30*time.Second)
	defer cancel()
	pool, err := pgxpool.New(ctx, url)
	if err != nil {
		t.Fatal(err)
	}
	defer pool.Close()
	if err := testdb.VerifyConnected(ctx, pool); err != nil {
		t.Fatal(err)
	}
	var exists bool
	if err := pool.QueryRow(ctx, "SELECT to_regclass('public.client_releases') IS NOT NULL OR to_regclass('public.client_release_retired_blobs') IS NOT NULL").Scan(&exists); err != nil || exists {
		t.Fatal("client release fixture requires an empty disposable database", err)
	}
	defer pool.Exec(context.Background(), "DROP TABLE IF EXISTS public.client_release_retired_blobs, public.client_releases")
	execFile := func(name string) {
		t.Helper()
		sql, err := os.ReadFile(filepath.Join("..", "..", "migrations", name))
		if err != nil {
			t.Fatal(err)
		}
		if _, err = pool.Exec(ctx, string(sql)); err != nil {
			t.Fatal(err)
		}
	}
	execFile("000122_client_releases.sql")
	if _, err := pool.Exec(ctx, `INSERT INTO public.client_releases
	  (id,version,platform,architecture,filename,sha256,size_bytes,status,published_at)
	  VALUES ('00000000-0000-4000-8000-000000000001','1.0.0','windows','amd64','a.zip',repeat('a',64),4,'published',now()-interval '1 day'),
	         ('00000000-0000-4000-8000-000000000002','1.0.1','windows','amd64','b.zip',repeat('b',64),4,'published',now()),
	         ('00000000-0000-4000-8000-000000000003','9.0.0','windows','amd64','c.zip',repeat('c',64),4,'withdrawn',now())`); err != nil {
		t.Fatal(err)
	}
	execFile("000148_single_client_release.sql")
	repo := NewRepository(pool)
	dir := filepath.Join(t.TempDir(), "private")
	if err := os.Mkdir(dir, 0700); err != nil {
		t.Fatal(err)
	}
	s := New(repo, dir)
	current, err := repo.Current(ctx, "windows", "amd64")
	if err != nil || current.Version != "1.0.1" {
		t.Fatalf("migration current: %+v %v", current, err)
	}
	if _, err := repo.Current(ctx, "windows", "arm64"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("missing architecture: %v", err)
	}
	if _, err := repo.Current(ctx, "windows", "386"); !errors.Is(err, ErrInvalid) {
		t.Fatalf("invalid architecture: %v", err)
	}
	upload := func(version, arch, body string) (Release, error) {
		return s.Upload(ctx, version, arch, "app.zip", "", bytes.NewBufferString("PK\x03\x04"+body))
	}
	next, err := upload("", "amd64", "next")
	if err != nil || next.Version != "1.0.2" {
		t.Fatalf("automatic version: %+v %v", next, err)
	}
	if _, err := repo.Public(ctx, current.ID); !errors.Is(err, ErrNotFound) {
		t.Fatalf("old release still public: %v", err)
	}
	if _, err := upload("bad", "amd64", "invalid"); !errors.Is(err, ErrInvalid) {
		t.Fatalf("invalid upload: %v", err)
	}
	for _, version := range []string{"0.9.0", "1.0.2", "1.0.2-beta"} {
		if _, err := upload(version, "amd64", "rejected"); !errors.Is(err, ErrVersionNotHigher) {
			t.Fatalf("version %s should be rejected: %v", version, err)
		}
	}
	replacement, err := upload("1.1.0", "amd64", "replacement")
	if err != nil || replacement.Version != "1.1.0" {
		t.Fatalf("higher version: %+v %v", replacement, err)
	}
	if _, err := os.Stat(filepath.Join(s.dir, next.SHA256)); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("replacement did not immediately remove retired blob: %v", err)
	}
	var wg sync.WaitGroup
	errs := make(chan error, 2)
	for _, body := range []string{"one", "two"} {
		wg.Add(1)
		go func(body string) {
			defer wg.Done()
			_, err := upload("", "arm64", body)
			errs <- err
		}(body)
	}
	wg.Wait()
	close(errs)
	for err := range errs {
		if err != nil {
			t.Fatal(err)
		}
	}
	arm, err := repo.Current(ctx, "windows", "arm64")
	if err != nil || arm.Version != "0.1.1" {
		t.Fatalf("concurrent replacement: %+v %v", arm, err)
	}
	s.CollectRetired(ctx)
	if _, err := os.Stat(filepath.Join(s.dir, next.SHA256)); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("retired file not removed: %v", err)
	}
	_, f, err := s.File(ctx, replacement.ID)
	if err != nil {
		t.Fatalf("current file missing: %v", err)
	}
	f.Close()
	// A failed filesystem removal must remain queued for startup recovery.
	path := filepath.Join(s.dir, replacement.SHA256)
	if err := os.Rename(path, path+".saved"); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(path, 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(path, "block"), []byte("fixture"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := s.Delete(ctx, replacement.ID); err != nil {
		t.Fatal(err)
	}
	var queued bool
	if err := pool.QueryRow(ctx, "SELECT EXISTS(SELECT 1 FROM public.client_release_retired_blobs WHERE sha256=$1)", replacement.SHA256).Scan(&queued); err != nil || !queued {
		t.Fatalf("failed deletion was not queued: %v", err)
	}
	if err := os.RemoveAll(path); err != nil {
		t.Fatal(err)
	}
	if err := os.Rename(path+".saved", path); err != nil {
		t.Fatal(err)
	}
	s.CollectRetired(ctx)
	if _, err := os.Stat(path); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("queued blob not recovered: %v", err)
	}
}
