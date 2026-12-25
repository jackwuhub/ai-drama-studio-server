package clientreleases

import (
	"bytes"
	"context"
	"errors"
	"os"
	"path/filepath"
	"testing"
)

func TestUploadRejectsInvalidInputs(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "private")
	if err := os.Mkdir(dir, 0700); err != nil {
		t.Fatal(err)
	}
	s := New(nil, dir)
	for _, tc := range []struct{ version, arch, filename, body string }{
		{"bad", "amd64", "app.zip", "PK\x03\x04"},
		{"1.2.3", "386", "app.zip", "PK\x03\x04"},
		{"1.2.3", "amd64", "../app.zip", "PK\x03\x04"},
		{"1.2.3", "amd64", "app.exe", "not an executable"},
		{"1.2.3", "amd64", "app.zip", "not a zip"},
	} {
		_, err := s.Upload(context.Background(), tc.version, tc.arch, tc.filename, "", bytes.NewBufferString(tc.body))
		if !errors.Is(err, ErrInvalid) {
			t.Errorf("%+v: got %v", tc, err)
		}
	}
}

func TestOpenFileChecksHashAndSize(t *testing.T) {
	dir := t.TempDir()
	hash := "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"
	if err := os.WriteFile(filepath.Join(dir, hash), []byte("test"), 0600); err != nil {
		t.Fatal(err)
	}
	s := New(nil, dir)
	_, f, err := s.openFile(Release{SHA256: hash, Size: 4})
	if err != nil {
		t.Fatal(err)
	}
	f.Close()
	for _, r := range []Release{{SHA256: "../file", Size: 4}, {SHA256: hash, Size: 5}} {
		if _, _, err := s.openFile(r); !errors.Is(err, ErrUnavailable) {
			t.Errorf("%+v: got %v", r, err)
		}
	}
}
