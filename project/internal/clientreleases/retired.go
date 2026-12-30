package clientreleases

import (
	"context"
	"errors"
	"log/slog"
	"os"
	"path/filepath"

	"github.com/jackc/pgx/v5"
)

// CollectRetired removes only explicitly retired, unreferenced content hashes.
// Failed removals stay queued for the next pass.
func (s *Service) CollectRetired(ctx context.Context) {
	if s.Repo == nil || !filepath.IsAbs(s.dir) {
		return
	}
	info, err := os.Lstat(s.dir)
	if err != nil || !info.IsDir() || info.Mode()&os.ModeSymlink != 0 || info.Mode().Perm()&0077 != 0 {
		return
	}
	hashes, err := s.Repo.retiredHashes(ctx)
	if err != nil {
		return
	}
	for _, hash := range hashes {
		if ctx.Err() != nil {
			return
		}
		if !hashPattern.MatchString(hash) {
			continue
		}
		s.collectRetiredHash(ctx, hash)
	}
}

// collectRetiredHash verifies references under the same lock as uploads.
// The caller supplies only a hash from the retired queue or a committed replacement.
func (s *Service) collectRetiredHash(ctx context.Context, hash string) {
	if s.Repo == nil || !hashPattern.MatchString(hash) || !filepath.IsAbs(s.dir) {
		return
	}
	info, err := os.Lstat(s.dir)
	if err != nil || !info.IsDir() || info.Mode()&os.ModeSymlink != 0 || info.Mode().Perm()&0077 != 0 {
		return
	}
	err = s.Repo.blobLock(ctx, hash, func(tx pgx.Tx) error {
		referenced, err := blobReferenced(ctx, tx, hash)
		if err != nil || referenced {
			return err
		}
		if err := os.Remove(filepath.Join(s.dir, hash)); err != nil && !errors.Is(err, os.ErrNotExist) {
			return err
		}
		return removeRetiredHash(ctx, tx, hash)
	})
	if err != nil {
		slog.Warn("retired client release cleanup failed")
	}
}
