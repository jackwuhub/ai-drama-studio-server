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

func TestNextVersion(t *testing.T) {
	for current, want := range map[string]string{
		"": "0.1.0", "1.9.9": "1.9.10", "2.0.0-beta.1": "2.0.1",
	} {
		got, err := NextVersion(current)
		if err != nil || got != want {
			t.Errorf("NextVersion(%q) = %q, %v; want %q", current, got, err, want)
		}
	}
	if _, err := NextVersion("invalid"); !errors.Is(err, ErrInvalid) {
		t.Fatalf("invalid version: %v", err)
	}
}

func TestCompareVersions(t *testing.T) {
	for _, tc := range []struct {
		a, b string
		want int
	}{
		{"1.2.10", "1.2.9", 1},
		{"1.10.0", "1.9.99", 1},
		{"2.0.0", "10.0.0", -1},
		{"1.2.3", "1.2.3", 0},
		{"01.2.3", "1.2.3", 0},
		{"1.2.3", "1.2.3-rc.1", 1},
		{"1.2.3-beta.10", "1.2.3-beta.2", 1},
		{"1.2.3-1", "1.2.3-alpha", -1},
		{"1.2.3-alpha", "1.2.3-alpha.1", -1},
	} {
		got, err := compareVersions(tc.a, tc.b)
		if err != nil || (got < 0 && tc.want != -1) || (got > 0 && tc.want != 1) || (got == 0 && tc.want != 0) {
			t.Errorf("compareVersions(%q, %q) = %d, %v; want %d", tc.a, tc.b, got, err, tc.want)
		}
	}
	if _, err := compareVersions("invalid", "1.0.0"); !errors.Is(err, ErrInvalid) {
		t.Fatalf("invalid version: %v", err)
	}
}
