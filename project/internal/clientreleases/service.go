package clientreleases

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"math/big"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
)

const MaxBytes int64 = 512 << 20

var ErrInvalid = errors.New("invalid client release")
var ErrVersionNotHigher = errors.New("client release version must be higher than current")
var ErrUnavailable = errors.New("client release storage unavailable")
var versionPattern = regexp.MustCompile(`^[0-9]+\.[0-9]+\.[0-9]+(?:-[A-Za-z0-9.-]+)?$`)
var hashPattern = regexp.MustCompile(`^[a-f0-9]{64}$`)

type Service struct {
	Repo *Repository
	dir  string
}

func New(repo *Repository, dir string) *Service { return &Service{Repo: repo, dir: dir} }

// NextVersion suggests the next patch for the current architecture.
func NextVersion(current string) (string, error) {
	if current == "" {
		return "0.1.0", nil
	}
	if !versionPattern.MatchString(current) || len(current) > 64 {
		return "", ErrInvalid
	}
	core, _, _ := strings.Cut(current, "-")
	parts := strings.Split(core, ".")
	patch, ok := new(big.Int).SetString(parts[2], 10)
	if !ok {
		return "", ErrInvalid
	}
	parts[2] = patch.Add(patch, big.NewInt(1)).String()
	next := strings.Join(parts, ".")
	if len(next) > 64 {
		return "", ErrInvalid
	}
	return next, nil
}

// compareVersions compares numeric core components and prerelease identifiers.
// A final release sorts after prereleases of the same core version.
func compareVersions(a, b string) (int, error) {
	if len(a) > 64 || len(b) > 64 || !versionPattern.MatchString(a) || !versionPattern.MatchString(b) {
		return 0, ErrInvalid
	}
	ac, ap, ah := strings.Cut(a, "-")
	bc, bp, bh := strings.Cut(b, "-")
	ax, bx := strings.Split(ac, "."), strings.Split(bc, ".")
	for i := range ax {
		x, _ := new(big.Int).SetString(ax[i], 10)
		y, _ := new(big.Int).SetString(bx[i], 10)
		if cmp := x.Cmp(y); cmp != 0 {
			return cmp, nil
		}
	}
	if ah != bh {
		if ah {
			return -1, nil
		}
		return 1, nil
	}
	if !ah {
		return 0, nil
	}
	ax, bx = strings.Split(ap, "."), strings.Split(bp, ".")
	for i := 0; i < len(ax) && i < len(bx); i++ {
		x, xn := new(big.Int).SetString(ax[i], 10)
		y, yn := new(big.Int).SetString(bx[i], 10)
		switch {
		case xn && yn:
			if cmp := x.Cmp(y); cmp != 0 {
				return cmp, nil
			}
		case xn:
			return -1, nil
		case yn:
			return 1, nil
		default:
			if cmp := strings.Compare(ax[i], bx[i]); cmp != 0 {
				return cmp, nil
			}
		}
	}
	switch {
	case len(ax) < len(bx):
		return -1, nil
	case len(ax) > len(bx):
		return 1, nil
	default:
		return 0, nil
	}
}
func (s *Service) Upload(ctx context.Context, version, arch, filename, notes string, file io.Reader) (Release, error) {
	var empty Release
	if (version != "" && !versionPattern.MatchString(version)) || len(version) > 64 || (arch != "amd64" && arch != "arm64") || len(notes) > 16000 {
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
	id, err := newID()
	if err != nil {
		return empty, ErrUnavailable
	}
	r := Release{ID: id, Version: version, Platform: "windows", Architecture: arch, Filename: filename, SHA256: digest, Size: n, Notes: notes}
	// A blob can be referenced by several releases. Serialize linking and
	// garbage collection using the same database lock.
	var retired string
	err = s.Repo.blobLock(ctx, digest, func(tx pgx.Tx) error {
		if err := os.Link(name, filepath.Join(s.dir, digest)); err != nil {
			if !errors.Is(err, os.ErrExist) || s.verifyFile(r) != nil {
				return ErrUnavailable
			}
		}
		var err error
		r, err = replace(ctx, tx, r, &retired)
		return err
	})
	if err != nil {
		s.collectBlob(ctx, digest)
		return empty, err
	}
	// Replacement is committed. Reclaim retired blobs immediately when no
	// architecture still references them; failures remain queued for startup
	// or the next upload.
	cleanup, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
	defer cancel()
	s.collectRetiredHash(cleanup, retired)
	s.CollectRetired(cleanup)
	return r, nil
}

func (s *Service) verifyFile(r Release) error {
	_, f, err := s.openFile(r)
	if err != nil {
		return err
	}
	defer f.Close()
	h := sha256.New()
	if _, err := io.Copy(h, f); err != nil || hex.EncodeToString(h.Sum(nil)) != r.SHA256 {
		return ErrUnavailable
	}
	return nil
}

func (s *Service) Delete(ctx context.Context, id string) error {
	r, err := s.Repo.Get(ctx, id)
	if err != nil {
		return err
	}
	if !hashPattern.MatchString(r.SHA256) || !filepath.IsAbs(s.dir) {
		return ErrUnavailable
	}
	err = s.Repo.blobLock(ctx, r.SHA256, func(tx pgx.Tx) error {
		return deleteRelease(ctx, tx, id, r.SHA256)
	})
	if err != nil {
		return err
	}
	cleanup, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
	defer cancel()
	s.collectRetiredHash(cleanup, r.SHA256)
	s.CollectRetired(cleanup)
	return nil
}

// A failed cleanup leaves an unreferenced file for later maintenance.
// It never removes a blob still referenced by another release.
func (s *Service) collectBlob(ctx context.Context, hash string) {
	if !hashPattern.MatchString(hash) || !filepath.IsAbs(s.dir) {
		return
	}
	err := s.Repo.blobLock(ctx, hash, func(tx pgx.Tx) error {
		referenced, err := blobReferenced(ctx, tx, hash)
		if err != nil || referenced {
			return err
		}
		err = os.Remove(filepath.Join(s.dir, hash))
		if errors.Is(err, os.ErrNotExist) {
			return nil
		}
		return err
	})
	if err != nil {
		slog.Warn("client release blob cleanup failed")
	}
}
func (s *Service) File(ctx context.Context, id string) (Release, *os.File, error) {
	r, err := s.Repo.Public(ctx, id)
	if err != nil {
		return r, nil, err
	}
	return s.openFile(r)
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
