package clientreleases

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"strings"
)

const MaxBytes int64 = 512 << 20

var ErrInvalid = errors.New("invalid client release")
var ErrUnavailable = errors.New("client release storage unavailable")
var versionPattern = regexp.MustCompile(`^[0-9]+\.[0-9]+\.[0-9]+(?:-[A-Za-z0-9.-]+)?$`)
var hashPattern = regexp.MustCompile(`^[a-f0-9]{64}$`)

type Service struct {
	Repo *Repository
	dir  string
}

func New(repo *Repository, dir string) *Service { return &Service{Repo: repo, dir: dir} }
func (s *Service) Upload(ctx context.Context, version, arch, filename, notes string, file io.Reader) (Release, error) {
	var empty Release
	if !versionPattern.MatchString(version) || len(version) > 64 || (arch != "amd64" && arch != "arm64") || len(notes) > 16000 {
		return empty, ErrInvalid
	}
	if filepath.Base(filename) != filename || len(filename) > 160 || strings.ContainsAny(filename, "\\\r\n\x00") {
		return empty, ErrInvalid
	}
	ext := strings.ToLower(filepath.Ext(filename))
	if ext != ".zip" && ext != ".exe" {
		return empty, ErrInvalid
	}
	if !filepath.IsAbs(s.dir) {
		return empty, ErrUnavailable
	}
	if err := os.MkdirAll(s.dir, 0700); err != nil {
		return empty, ErrUnavailable
	}
	info, err := os.Lstat(s.dir)
	if err != nil || !info.IsDir() || info.Mode()&os.ModeSymlink != 0 || info.Mode().Perm()&0077 != 0 {
		return empty, ErrUnavailable
	}
	tmp, err := os.CreateTemp(s.dir, ".upload-")
	if err != nil {
		return empty, ErrUnavailable
	}
	name := tmp.Name()
	defer os.Remove(name)
	h := sha256.New()
	n, err := io.Copy(io.MultiWriter(tmp, h), io.LimitReader(file, MaxBytes+1))
	if err == nil {
		err = tmp.Sync()
	}
	closeErr := tmp.Close()
	if err != nil || closeErr != nil || n < 4 || n > MaxBytes {
		return empty, ErrInvalid
	}
	f, err := os.Open(name)
	if err != nil {
		return empty, ErrUnavailable
	}
	magic := make([]byte, 4)
	_, err = io.ReadFull(f, magic)
	f.Close()
	if err != nil || (ext == ".zip" && string(magic) != "PK\x03\x04") || (ext == ".exe" && string(magic[:2]) != "MZ") {
		return empty, ErrInvalid
	}
	digest := hex.EncodeToString(h.Sum(nil))
	// Immutable content-addressed files may be shared by multiple versions.
	if err = os.Link(name, filepath.Join(s.dir, digest)); err != nil && !errors.Is(err, os.ErrExist) {
		return empty, ErrUnavailable
	}
	id, err := newID()
	if err != nil {
		return empty, ErrUnavailable
	}
	return s.Repo.Create(ctx, Release{ID: id, Version: version, Platform: "windows", Architecture: arch, Filename: filename, SHA256: digest, Size: n, Notes: notes})
}
func (s *Service) File(ctx context.Context, id string) (Release, *os.File, error) {
	r, err := s.Repo.Public(ctx, id)
	if err != nil {
		return r, nil, err
	}
	return s.openFile(r)
}

func (s *Service) SetStatus(ctx context.Context, id, status string) (Release, error) {
	if status != "published" && status != "withdrawn" {
		return Release{}, ErrInvalid
	}
	if status == "published" {
		r, err := s.Repo.Get(ctx, id)
		if err != nil {
			return r, err
		}
		_, f, err := s.openFile(r)
		if err != nil {
			return r, err
		}
		defer f.Close()
		h := sha256.New()
		if _, err := io.Copy(h, f); err != nil || hex.EncodeToString(h.Sum(nil)) != r.SHA256 {
			return r, ErrUnavailable
		}
	}
	return s.Repo.SetStatus(ctx, id, status)
}

func (s *Service) openFile(r Release) (Release, *os.File, error) {
	if !filepath.IsAbs(s.dir) || !hashPattern.MatchString(r.SHA256) {
		return r, nil, ErrUnavailable
	}
	root, err := os.OpenRoot(s.dir)
	if err != nil {
		return r, nil, ErrUnavailable
	}
	defer root.Close()
	f, err := root.Open(r.SHA256)
	if err != nil {
		return r, nil, ErrUnavailable
	}
	info, err := f.Stat()
	if err != nil || !info.Mode().IsRegular() || info.Size() != r.Size {
		f.Close()
		return r, nil, ErrUnavailable
	}
	return r, f, nil
}

func newID() (string, error) {
	b := make([]byte, 16)
	if _, err := rand.Read(b); err != nil {
		return "", err
	}
	b[6] = b[6]&15 | 64
	b[8] = b[8]&63 | 128
	return fmt.Sprintf("%x-%x-%x-%x-%x", b[:4], b[4:6], b[6:8], b[8:10], b[10:]), nil
}
