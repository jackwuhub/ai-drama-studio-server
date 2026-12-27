package tempassets

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"io"
	"os"
	"path/filepath"
	"strings"
	"time"

	"ai-drama-studio-server/internal/media"
)

type boundedAssetWriter struct {
	w         io.Writer
	remaining int64
}

func (w *boundedAssetWriter) Write(p []byte) (int, error) {
	if int64(len(p)) > w.remaining {
		return 0, ErrQuota
	}
	n, err := w.w.Write(p)
	w.remaining -= int64(n)
	return n, err
}

// PutVideoStream reserves quota, streams into an unpublished file, checks MP4
// boundaries using random access, then publishes the signed result. No network
// transfer or full-file rewrite occurs during publication.
func (s *Store) PutVideoStream(ctx context.Context, owner, job string, fill func(io.Writer) error) (Asset, error) {
	if s == nil || !s.cfg.Results || !jobIDPattern.MatchString(owner) || !jobIDPattern.MatchString(job) || fill == nil {
		return Asset{}, ErrUnavailable
	}
	unlock, err := s.lock(ctx)
	if err != nil {
		return Asset{}, err
	}
	all, err := s.manifests()
	if err != nil {
		unlock()
		return Asset{}, err
	}
	var total, user int64
	userFiles, totalFiles := 0, len(all)
	known := make(map[string]bool, len(all))
	for _, m := range all {
		known[m.ID] = true
		total += m.Bytes
		if m.OwnerID == owner {
			user += m.Bytes
			userFiles++
		}
	}
	entries, err := os.ReadDir(s.cfg.Dir)
	if err != nil {
		unlock()
		return Asset{}, ErrUnavailable
	}
	for _, entry := range entries {
		if strings.HasSuffix(entry.Name(), ".bin") && !known[strings.TrimSuffix(entry.Name(), ".bin")] {
			info, e := entry.Info()
			if e != nil {
				unlock()
				return Asset{}, ErrUnavailable
			}
			total += info.Size()
			totalFiles++
		}
	}
	reserved := min(s.cfg.MaxFileBytes, int64(media.MaxGeneratedVideoBytes), s.cfg.MaxUserBytes-user, s.cfg.MaxTotalBytes-total)
	if reserved <= 0 || totalFiles >= s.cfg.MaxTotalFiles || userFiles >= s.cfg.MaxUserFiles {
		unlock()
		return Asset{}, ErrQuota
	}
	var random [16]byte
	if _, err = rand.Read(random[:]); err != nil {
		unlock()
		return Asset{}, ErrUnavailable
	}
	id := hex.EncodeToString(random[:])
	f, err := os.OpenFile(filepath.Join(s.cfg.Dir, id+".bin"), os.O_CREATE|os.O_EXCL|os.O_RDWR, 0600)
	if err != nil {
		unlock()
		return Asset{}, ErrUnavailable
	}
	now := s.now().UTC()
	m := Metadata{ID: id, OwnerID: owner, JobID: job, MIME: "video/mp4", Field: "video", Bytes: reserved,
		CreatedAt: now, ExpiresAt: now.Add(s.cfg.TTL).Truncate(time.Second), Staging: true}
	if err = s.writeMetadata(m); err != nil {
		f.Close()
		s.remove(id)
		unlock()
		return Asset{}, err
	}
	unlock()
	published := false
	defer func() {
		f.Close()
		if !published {
			cleanup, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
			defer cancel()
			if release, e := s.lock(cleanup); e == nil {
				_ = s.remove(id)
				release()
			}
		}
	}()
	if err = fill(&boundedAssetWriter{w: f, remaining: reserved}); err != nil {
		return Asset{}, err
	}
	if err = ctx.Err(); err != nil {
		return Asset{}, err
	}
	info, err := f.Stat()
	if err != nil || media.ValidateVideoFile(f, info.Size()) != nil {
		return Asset{}, ErrUnavailable
	}
	if err = f.Sync(); err != nil {
		return Asset{}, ErrUnavailable
	}
	release, err := s.lock(ctx)
	if err != nil {
		return Asset{}, err
	}
	defer release()
	now = s.now().UTC()
	m.Staging = false
	m.Bytes = info.Size()
	m.CreatedAt = now
	m.ExpiresAt = now.Add(s.cfg.TTL).Truncate(time.Second)
	if err = s.writeMetadata(m); err != nil {
		return Asset{}, err
	}
	published = true
	return s.asset(m, "video"), nil
}
