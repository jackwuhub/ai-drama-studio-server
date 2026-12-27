// Package tempassets hosts short-lived input files and generated results.
package tempassets

import (
	"context"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"

	"ai-drama-studio-server/internal/media"
)

var (
	ErrUnavailable = errors.New("temporary asset storage unavailable")
	ErrQuota       = errors.New("temporary asset quota exceeded")
	ErrNotFound    = errors.New("temporary asset not available")
)

const PublicPath = "/api/v1/temporary-assets/"
const ResultPath = "/api/v1/generated-images/"

var assetIDPattern = regexp.MustCompile(`^[a-f0-9]{32}$`)
var jobIDPattern = regexp.MustCompile(`^[a-f0-9]{8}-[a-f0-9]{4}-[a-f0-9]{4}-[a-f0-9]{4}-[a-f0-9]{12}$`)

type Config struct {
	Dir, PublicOrigin                         string
	Results                                   bool
	Secret                                    []byte
	TTL, Grace                                time.Duration
	MaxFileBytes, MaxUserBytes, MaxTotalBytes int64
	MaxUserFiles, MaxTotalFiles               int
}
type Upload struct {
	Field, MIME string
	Data        []byte
}
type Asset struct {
	ID, Field, URL string
	ExpiresAt      time.Time
}
type Metadata struct {
	Staging     bool       `json:"staging,omitempty"`
	ID          string     `json:"id"`
	OwnerID     string     `json:"owner_id"`
	JobID       string     `json:"job_id"`
	MIME        string     `json:"mime"`
	Field       string     `json:"field,omitempty"`
	Bytes       int64      `json:"bytes"`
	CreatedAt   time.Time  `json:"created_at"`
	ExpiresAt   time.Time  `json:"expires_at"`
	DeleteAfter *time.Time `json:"delete_after,omitempty"`
}
type JobState func(context.Context, string) (string, error)
type Store struct {
	cfg Config
	mu  sync.Mutex
	now func() time.Time
}

// PublicOrigin returns the configured HTTPS origin for hosted resources.
func (s *Store) PublicOrigin() string {
	if s == nil {
		return ""
	}
	return s.cfg.PublicOrigin
}

func New(cfg Config) (*Store, error) {
	u, err := url.Parse(cfg.PublicOrigin)
	if err != nil || u.Scheme != "https" || u.Hostname() == "" || u.User != nil || u.RawQuery != "" || u.Fragment != "" || (u.Path != "" && u.Path != "/") || len(cfg.Secret) < 32 {
		return nil, ErrUnavailable
	}
	cfg.PublicOrigin = strings.TrimSuffix(u.String(), "/")
	if media.ValidateURL(cfg.PublicOrigin+PublicPath+"check", []string{u.Hostname()}) != nil {
		return nil, ErrUnavailable
	}
	if !filepath.IsAbs(cfg.Dir) {
		return nil, ErrUnavailable
	}
	if cfg.TTL == 0 {
		cfg.TTL = 24 * time.Hour
	}
	if cfg.Grace == 0 {
		cfg.Grace = 15 * time.Minute
	}
	if cfg.MaxFileBytes == 0 {
		cfg.MaxFileBytes = 100 << 20
	}
	if cfg.MaxUserBytes == 0 {
		cfg.MaxUserBytes = 512 << 20
	}
	if cfg.MaxTotalBytes == 0 {
		cfg.MaxTotalBytes = 5 << 30
	}
	if cfg.MaxUserFiles == 0 {
		cfg.MaxUserFiles = 1024
	}
	if cfg.MaxTotalFiles == 0 {
		cfg.MaxTotalFiles = 10000
	}
	if cfg.MaxUserFiles < 1 || cfg.MaxUserFiles > cfg.MaxTotalFiles {
		return nil, ErrUnavailable
	}
	if cfg.TTL < time.Minute || cfg.TTL > 7*24*time.Hour || cfg.Grace < time.Second || cfg.Grace > cfg.TTL || cfg.MaxFileBytes < 1 || cfg.MaxFileBytes > cfg.MaxUserBytes || cfg.MaxUserBytes > cfg.MaxTotalBytes {
		return nil, ErrUnavailable
	}
	if os.MkdirAll(cfg.Dir, 0700) != nil {
		return nil, ErrUnavailable
	}
	info, err := os.Lstat(cfg.Dir)
	if err != nil || !info.IsDir() || info.Mode()&os.ModeSymlink != 0 || info.Mode().Perm()&0077 != 0 {
		return nil, ErrUnavailable
	}
	cfg.Secret = append([]byte(nil), cfg.Secret...)
	return &Store{cfg: cfg, now: time.Now}, nil
}

// lock serializes quotas and manifests across processes sharing the directory.
func (s *Store) lock(ctx context.Context) (func(), error) {
	if s == nil {
		return nil, ErrUnavailable
	}
	s.mu.Lock()
	f, err := os.OpenFile(filepath.Join(s.cfg.Dir, ".lock"), os.O_CREATE|os.O_RDWR, 0600)
	if err != nil {
		s.mu.Unlock()
		return nil, ErrUnavailable
	}
	for {
		err = syscall.Flock(int(f.Fd()), syscall.LOCK_EX|syscall.LOCK_NB)
		if err == nil {
			return func() { _ = syscall.Flock(int(f.Fd()), syscall.LOCK_UN); _ = f.Close(); s.mu.Unlock() }, nil
		}
		if !errors.Is(err, syscall.EWOULDBLOCK) && !errors.Is(err, syscall.EAGAIN) {
			_ = f.Close()
			s.mu.Unlock()
			return nil, ErrUnavailable
		}
		select {
		case <-ctx.Done():
			_ = f.Close()
			s.mu.Unlock()
			return nil, ctx.Err()
		case <-time.After(25 * time.Millisecond):
		}
	}
}
func (s *Store) metadata(id string) (Metadata, error) {
	var m Metadata
	if !assetIDPattern.MatchString(id) {
		return m, ErrNotFound
	}
	root, err := os.OpenRoot(s.cfg.Dir)
	if err != nil {
		return m, ErrUnavailable
	}
	defer root.Close()
	f, err := root.Open(id + ".json")
	if err != nil {
		return m, ErrNotFound
	}
	defer f.Close()
	d := json.NewDecoder(io.LimitReader(f, 4096))
	if d.Decode(&m) != nil || m.ID != id || m.Bytes <= 0 || !jobIDPattern.MatchString(m.OwnerID) || !jobIDPattern.MatchString(m.JobID) {
		return Metadata{}, ErrUnavailable
	}
	return m, nil
}
func (s *Store) manifests() ([]Metadata, error) {
	entries, err := os.ReadDir(s.cfg.Dir)
	if err != nil {
		return nil, ErrUnavailable
	}
	out := []Metadata{}
	for _, e := range entries {
		id := strings.TrimSuffix(e.Name(), ".json")
		if e.IsDir() || !strings.HasSuffix(e.Name(), ".json") || !assetIDPattern.MatchString(id) {
			continue
		}
		m, err := s.metadata(id)
		if err != nil {
			return nil, err
		}
		out = append(out, m)
	}
	return out, nil
}
func (s *Store) writeMetadata(m Metadata) error {
	raw, err := json.Marshal(m)
	if err != nil {
		return ErrUnavailable
	}
	path := filepath.Join(s.cfg.Dir, m.ID+".json")
	temporary := path + ".partial"
	f, err := os.OpenFile(temporary, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0600)
	if err != nil {
		return ErrUnavailable
	}
	_, err = f.Write(raw)
	if err == nil {
		err = f.Sync()
	}
	closeErr := f.Close()
	if err == nil {
		err = closeErr
	}
	if err != nil {
		_ = os.Remove(temporary)
		return ErrUnavailable
	}
	if os.Rename(temporary, path) != nil {
		return ErrUnavailable
	}
	return nil
}
func validMIME(m string) bool {
	switch m {
	case "image/png", "image/jpeg", "image/webp", "video/mp4", "video/quicktime", "video/webm", "audio/mpeg", "audio/wav", "audio/x-wav", "audio/mp4", "audio/ogg":
		return true
	}
	return false
}
func (s *Store) signature(id string, expires int64) string {
	mac := hmac.New(sha256.New, s.cfg.Secret)
	namespace := "temporary-input-v1"
	if s.cfg.Results {
		namespace = "generated-image-v1"
	}
	_, _ = fmt.Fprintf(mac, "%s\n%s\n%d", namespace, id, expires)
	return hex.EncodeToString(mac.Sum(nil))
}
func (s *Store) asset(m Metadata, field string) Asset {
	exp := m.ExpiresAt.Unix()
	path := PublicPath
	if s.cfg.Results {
		path = ResultPath
	}
	link := s.cfg.PublicOrigin + path + m.ID + "?expires=" + strconv.FormatInt(exp, 10) + "&signature=" + s.signature(m.ID, exp)
	return Asset{m.ID, field, link, m.ExpiresAt}
}

// PutBatch is internal: the generation adapter must validate actual media bytes
// before calling it. Fields are kept for upstream assembly, never in filenames.
func (s *Store) PutBatch(ctx context.Context, owner, job string, files []Upload) ([]Asset, error) {
	return s.putBatch(ctx, owner, job, files, time.Time{})
}

// PutResultUntil limits a hosted preview to its original authorization window.
func (s *Store) PutResultUntil(ctx context.Context, owner, job string, file Upload, deadline time.Time) ([]Asset, error) {
	if s == nil || !s.cfg.Results || !deadline.After(s.now()) {
		return nil, ErrUnavailable
	}
	return s.putBatch(ctx, owner, job, []Upload{file}, deadline)
}

func (s *Store) putBatch(ctx context.Context, owner, job string, files []Upload, deadline time.Time) ([]Asset, error) {
	if !jobIDPattern.MatchString(owner) || !jobIDPattern.MatchString(job) || len(files) == 0 || len(files) > 256 {
		return nil, ErrUnavailable
	}
	unlock, err := s.lock(ctx)
	if err != nil {
		return nil, err
	}
	defer unlock()
	var needed int64
	for _, file := range files {
		n := int64(len(file.Data))
		if n == 0 || n > s.cfg.MaxFileBytes || (!validMIME(file.MIME) && !(s.cfg.Results && file.MIME == "image/gif")) || file.Field == "" {
			return nil, ErrUnavailable
		}
		needed += n
	}
	all, err := s.manifests()
	if err != nil {
		return nil, err
	}
	var total, user int64
	totalFiles, userFiles := len(all), 0
	for _, m := range all {
		total += m.Bytes
		if m.OwnerID == owner {
			user += m.Bytes
			userFiles++
		}
	}
	// Count orphan data too, so a crash cannot free accounting while consuming disk.
	entries, err := os.ReadDir(s.cfg.Dir)
	if err != nil {
		return nil, ErrUnavailable
	}
	known := map[string]bool{}
	for _, m := range all {
		known[m.ID] = true
	}
	for _, entry := range entries {
		if strings.HasSuffix(entry.Name(), ".bin") && !known[strings.TrimSuffix(entry.Name(), ".bin")] {
			info, e := entry.Info()
			if e != nil {
				return nil, ErrUnavailable
			}
			total += info.Size()
			totalFiles++
		}
	}
	if totalFiles+len(files) > s.cfg.MaxTotalFiles || userFiles+len(files) > s.cfg.MaxUserFiles || total > s.cfg.MaxTotalBytes-needed || user > s.cfg.MaxUserBytes-needed {
		return nil, ErrQuota
	}
	out := make([]Asset, 0, len(files))
	created := []string{}
	cleanup := func() {
		for _, id := range created {
			_ = os.Remove(filepath.Join(s.cfg.Dir, id+".bin"))
			_ = os.Remove(filepath.Join(s.cfg.Dir, id+".json"))
			_ = os.Remove(filepath.Join(s.cfg.Dir, id+".json.partial"))
		}
	}
	for _, file := range files {
		if ctx.Err() != nil {
			cleanup()
			return nil, ctx.Err()
		}
		var random [16]byte
		if _, err = rand.Read(random[:]); err != nil {
			cleanup()
			return nil, ErrUnavailable
		}
		id := hex.EncodeToString(random[:])
		f, e := os.OpenFile(filepath.Join(s.cfg.Dir, id+".bin"), os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
		if e != nil {
			cleanup()
			return nil, ErrUnavailable
		}
		created = append(created, id)
		_, e = f.Write(file.Data)
		if e == nil {
			e = f.Sync()
		}
		closeErr := f.Close()
		if e == nil {
			e = closeErr
		}
		if e != nil {
			cleanup()
			return nil, ErrUnavailable
		}
		now := s.now().UTC()
		m := Metadata{ID: id, OwnerID: owner, JobID: job, MIME: file.MIME, Field: file.Field, Bytes: int64(len(file.Data)), CreatedAt: now, ExpiresAt: now.Add(s.cfg.TTL).Truncate(time.Second)}
		if !deadline.IsZero() && deadline.Before(m.ExpiresAt) {
			m.ExpiresAt = deadline.Truncate(time.Second)
		}
		if s.writeMetadata(m) != nil {
			cleanup()
			return nil, ErrUnavailable
		}
		out = append(out, s.asset(m, file.Field))
	}
	return out, nil
}

// Discard removes staged inputs when the generation transaction did not commit.
func (s *Store) Discard(ctx context.Context, ids []string) error {
	unlock, err := s.lock(ctx)
	if err != nil {
		return err
	}
	defer unlock()
	for _, id := range ids {
		if !assetIDPattern.MatchString(id) {
			return ErrNotFound
		}
		if err = s.remove(id); err != nil {
			return err
		}
	}
	return nil
}
func (s *Store) remove(id string) error {
	// Data first: leave the manifest for a later retry if data deletion failed.
	for _, suffix := range []string{".bin", ".json", ".json.partial"} {
		if err := os.Remove(filepath.Join(s.cfg.Dir, id+suffix)); err != nil && !errors.Is(err, os.ErrNotExist) {
			return ErrUnavailable
		}
	}
	return nil
}

// Open authenticates before reading and returns a seekable file for HEAD/Range.
func (s *Store) Open(id, expiry, signature string) (*os.File, Metadata, error) {
	if s == nil || !assetIDPattern.MatchString(id) {
		return nil, Metadata{}, ErrNotFound
	}
	exp, err := strconv.ParseInt(expiry, 10, 64)
	if err != nil || s.now().Unix() >= exp || len(signature) != 64 || !hmac.Equal([]byte(s.signature(id, exp)), []byte(signature)) {
		return nil, Metadata{}, ErrNotFound
	}
	m, err := s.metadata(id)
	if err != nil || m.Staging || m.ExpiresAt.Unix() != exp || m.DeleteAfter != nil && !s.now().Before(*m.DeleteAfter) {
		return nil, Metadata{}, ErrNotFound
	}
	root, err := os.OpenRoot(s.cfg.Dir)
	if err != nil {
		return nil, Metadata{}, ErrNotFound
	}
	defer root.Close()
	f, err := root.Open(id + ".bin")
	if err != nil {
		return nil, Metadata{}, ErrNotFound
	}
	info, err := f.Stat()
	if err != nil || !info.Mode().IsRegular() || info.Size() != m.Bytes {
		_ = f.Close()
		return nil, Metadata{}, ErrNotFound
	}
	return f, m, nil
}

// Sweep keeps asynchronous/unknown work until the hard TTL, observes terminal
// jobs once, and persists the grace deadline so restarts do not reset it.
// Missing jobs are not terminal evidence: operator probes use private IDs and
// there can also be a gap between staging and committing a generation job.
func (s *Store) Sweep(ctx context.Context, state JobState) (int, error) {
	unlock, err := s.lock(ctx)
	if err != nil {
		return 0, err
	}
	defer unlock()
	all, err := s.manifests()
	if err != nil {
		return 0, err
	}
	now := s.now()
	removed := 0
	states := map[string]string{}
	for _, m := range all {
		if ctx.Err() != nil {
			return removed, ctx.Err()
		}
		due := !now.Before(m.ExpiresAt) || m.DeleteAfter != nil && !now.Before(*m.DeleteAfter)
		if !s.cfg.Results && !due && m.DeleteAfter == nil && state != nil {
			status, ok := states[m.JobID]
			if !ok {
				status, err = state(ctx, m.JobID)
				if err != nil {
					continue
				}
				states[m.JobID] = status
			}
			switch status {
			case "succeeded", "failed", "expired", "cancelled", "canceled":
				deadline := now.Add(s.cfg.Grace)
				m.DeleteAfter = &deadline
				if s.writeMetadata(m) != nil {
					return removed, ErrUnavailable
				}
			}
		}
		if due {
			if s.remove(m.ID) != nil {
				return removed, ErrUnavailable
			}
			removed++
		}
	}
	// Remove crash leftovers only after the same hard TTL.
	entries, err := os.ReadDir(s.cfg.Dir)
	if err != nil {
		return removed, ErrUnavailable
	}
	for _, e := range entries {
		if e.IsDir() || e.Name() == ".lock" {
			continue
		}
		id := strings.TrimSuffix(strings.TrimSuffix(e.Name(), ".json.partial"), ".bin")
		if assetIDPattern.MatchString(id) && (strings.HasSuffix(e.Name(), ".json.partial") || strings.HasSuffix(e.Name(), ".bin")) {
			info, e2 := e.Info()
			if e2 != nil {
				return removed, ErrUnavailable
			}
			if _, e2 = s.metadata(id); e2 == nil {
				continue
			}
			if now.Sub(info.ModTime()) >= s.cfg.TTL {
				if os.Remove(filepath.Join(s.cfg.Dir, e.Name())) != nil {
					return removed, ErrUnavailable
				}
			}
		}
	}
	return removed, nil
}

// NewResultStore keeps generated media separate from temporary inputs.
func (s *Store) NewResultStore() (*Store, error) {
	if s == nil {
		return nil, nil
	}
	cfg := s.cfg
	cfg.Dir = filepath.Join(cfg.Dir, "generated-results")
	cfg.Results = true
	// Generated video results can be larger than uploaded inputs. Keep the
	// configured user and total quotas as independent bounds.
	if cfg.MaxFileBytes == 100<<20 {
		cfg.MaxFileBytes = min(int64(media.MaxGeneratedVideoBytes), cfg.MaxUserBytes)
	}
	cfg.TTL = time.Hour
	cfg.Grace = time.Minute
	return New(cfg)
}

// ReadResult reads a signed link issued by this result store without HTTP.
func (s *Store) ReadResult(raw string) ([]byte, string, error) {
	if s == nil || !s.cfg.Results {
		return nil, "", ErrNotFound
	}
	u, err := url.Parse(raw)
	if err != nil || !strings.HasPrefix(u.Path, ResultPath) {
		return nil, "", ErrNotFound
	}
	origin := u.Scheme + "://" + u.Host
	// Previously issued API links still identify the same signed local result.
	if origin != s.cfg.PublicOrigin && !(s.cfg.PublicOrigin == "https://static.yuchuangworks.com" && origin == "https://api.yuchuangworks.com") {
		return nil, "", ErrNotFound
	}
	id := strings.TrimPrefix(u.Path, ResultPath)
	q, err := url.ParseQuery(u.RawQuery)
	if err != nil || len(q) != 2 || len(q["expires"]) != 1 || len(q["signature"]) != 1 {
		return nil, "", ErrNotFound
	}
	f, m, err := s.Open(id, q.Get("expires"), q.Get("signature"))
	if err != nil {
		return nil, "", err
	}
	defer f.Close()
	data, err := io.ReadAll(io.LimitReader(f, s.cfg.MaxFileBytes+1))
	if err != nil || int64(len(data)) != m.Bytes {
		return nil, "", ErrUnavailable
	}
	return data, m.MIME, nil
}

// ResultForJob finds an unexpired result previously stored for this owner and job.
func (s *Store) ResultForJob(ctx context.Context, owner, job, mime string) (Asset, error) {
	if s == nil || !s.cfg.Results || !jobIDPattern.MatchString(owner) || !jobIDPattern.MatchString(job) {
		return Asset{}, ErrNotFound
	}
	unlock, err := s.lock(ctx)
	if err != nil {
		return Asset{}, err
	}
	defer unlock()
	items, err := s.manifests()
	if err != nil {
		return Asset{}, err
	}
	var latest Metadata
	for _, item := range items {
		if !item.Staging && item.OwnerID == owner && item.JobID == job && item.MIME == mime && s.now().Before(item.ExpiresAt) && item.DeleteAfter == nil && item.CreatedAt.After(latest.CreatedAt) {
			latest = item
		}
	}
	if latest.ID == "" {
		return Asset{}, ErrNotFound
	}
	return s.asset(latest, "result"), nil
}

// AssetForURL verifies a signed result link and its ownership before reuse.
func (s *Store) AssetForURL(ctx context.Context, owner, job, raw string) (Asset, error) {
	asset, _, err := s.DescribeResultURL(ctx, owner, job, raw)
	return asset, err
}

// DescribeResultURL verifies the signed link and ownership without reading media bytes.
func (s *Store) DescribeResultURL(ctx context.Context, owner, job, raw string) (Asset, string, error) {
	if s == nil || !s.cfg.Results || !jobIDPattern.MatchString(owner) || !jobIDPattern.MatchString(job) {
		return Asset{}, "", ErrNotFound
	}
	u, err := url.Parse(raw)
	if err != nil || u.Scheme+"://"+u.Host != s.cfg.PublicOrigin || !strings.HasPrefix(u.Path, ResultPath) {
		return Asset{}, "", ErrNotFound
	}
	id := strings.TrimPrefix(u.Path, ResultPath)
	q, err := url.ParseQuery(u.RawQuery)
	if err != nil || len(q) != 2 || len(q["expires"]) != 1 || len(q["signature"]) != 1 {
		return Asset{}, "", ErrNotFound
	}
	f, m, err := s.Open(id, q.Get("expires"), q.Get("signature"))
	if err != nil {
		return Asset{}, "", err
	}
	f.Close()
	if m.OwnerID != owner || m.JobID != job {
		return Asset{}, "", ErrNotFound
	}
	return s.asset(m, m.Field), m.MIME, nil
}

// ResultForField finds a previously committed result for an internal cache key.
func (s *Store) ResultForField(ctx context.Context, owner, job, field string) (Asset, error) {
	if s == nil || !s.cfg.Results || !jobIDPattern.MatchString(owner) || !jobIDPattern.MatchString(job) || field == "" {
		return Asset{}, ErrNotFound
	}
	unlock, err := s.lock(ctx)
	if err != nil {
		return Asset{}, err
	}
	defer unlock()
	items, err := s.manifests()
	if err != nil {
		return Asset{}, err
	}
	var latest Metadata
	for _, m := range items {
		if !m.Staging && m.OwnerID == owner && m.JobID == job && m.Field == field && m.DeleteAfter == nil && s.now().Before(m.ExpiresAt) && m.CreatedAt.After(latest.CreatedAt) {
			latest = m
		}
	}
	if latest.ID == "" {
		return Asset{}, ErrNotFound
	}
	return s.asset(latest, "result"), nil
}
