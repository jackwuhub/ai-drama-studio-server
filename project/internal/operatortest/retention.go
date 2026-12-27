package operatortest

import (
	"context"
	"encoding/json"
	"io"
	"os"
	"path/filepath"
	"strings"
	"time"

	"ai-drama-studio-server/internal/generation"
)

const (
	receiptLifetime = 30 * time.Minute
	mediaLifetime   = 20 * time.Minute
)

// RunReceiptCleanup sweeps the local journal until the API shuts down. The
// idempotency reservations are intentionally not subject to expiry.
func (s *Service) RunReceiptCleanup(ctx context.Context) {
	ticker := time.NewTicker(5 * time.Minute)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case now := <-ticker.C:
			s.cleanupReceipts(now)
		}
	}
}

func (s *Service) cleanupReceipts(now time.Time) {
	dirs, _ := os.ReadDir(s.dir)
	for _, dir := range dirs {
		if !dir.IsDir() || !idPattern.MatchString(dir.Name()) {
			continue
		}
		base := filepath.Join(s.dir, dir.Name())
		files, _ := os.ReadDir(base)
		for _, file := range files {
			if !file.Type().IsRegular() {
				continue
			}
			name := file.Name()
			info, err := file.Info()
			if err != nil {
				continue
			}
			age := now.Sub(info.ModTime())
			path := filepath.Join(base, name)
			if id, ok := strings.CutSuffix(name, ".json"); ok && idPattern.MatchString(id) && age >= receiptLifetime {
				s.compactReceipt(path, id, now, info)
				continue
			}
			if id, ok := strings.CutSuffix(name, ".json.media"); ok && idPattern.MatchString(id) && age >= mediaLifetime {
				s.removeExpiredMedia(path, id, info)
				continue
			}
			id, suffix, ok := strings.Cut(name, ".json.")
			if ok && idPattern.MatchString(id) && age >= receiptLifetime &&
				(suffix == "tmp" || strings.HasPrefix(suffix, "tmp-") || suffix == "media.tmp" || strings.HasPrefix(suffix, "media.tmp-")) {
				_ = os.Remove(path)
			}
		}
	}
}

func (s *Service) removeExpiredMedia(path, id string, info os.FileInfo) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.active[id] == "" && unchangedFile(path, info) {
		_ = os.Remove(path)
	}
}

func unchangedFile(path string, before os.FileInfo) bool {
	latest, err := os.Stat(path)
	return err == nil && os.SameFile(before, latest) && latest.ModTime().Equal(before.ModTime()) && latest.Size() == before.Size()
}

func (s *Service) compactReceipt(path, id string, now time.Time, info os.FileInfo) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.active[id] != "" {
		return
	}
	f, err := os.Open(path)
	if err != nil {
		return
	}
	defer f.Close()
	const maxReceiptBytes = 1 << 20
	raw, err := io.ReadAll(io.LimitReader(f, maxReceiptBytes+1))
	var old journal
	if err != nil || len(raw) > maxReceiptBytes || json.Unmarshal(raw, &old) != nil || old.ID != id || old.Compacted ||
		old.ResumeUntil != nil && old.ResumeUntil.After(now) || old.Expires.After(now) {
		return
	}
	status := old.Status
	if !terminal(status) {
		status = "submit_unknown"
		if old.TaskID != "" || old.Status == generation.ProbeObservationPending {
			status = generation.ProbeObservationPending
		}
	} else if legacyProbeObservationTimeout(old) {
		status = generation.ProbeObservationPending
	} else if old.Mode == generation.ProbeText && status == "submit_unknown" && old.RequestID != "" && old.Text != "" && old.Billing.Status == "matched" {
		status = "failed"
	}
	compact := journal{
		Receipt: Receipt{ID: old.ID, ModelID: old.ModelID, Mode: old.Mode, Status: status,
			PriceVersionID: old.PriceVersionID, TemplateVersion: old.TemplateVersion, UnsavedConfiguration: old.UnsavedConfiguration,
			LegacyPrivateOutput: old.LegacyPrivateOutput, Stream: old.Stream, Billing: Billing{Status: "unavailable"}},
		RequestedMode: old.RequestedMode, InputDigest: old.InputDigest, Compacted: true,
	}
	raw, err = json.Marshal(compact)
	// Another API process may share the directory. Do not replace a receipt
	// updated since the sweep began, and never unlink the reservation path.
	if err == nil && unchangedFile(path, info) {
		_ = persistCheckpoint(path, raw)
	}
}
