package generation

import (
	"context"
	"encoding/json"
	"math"
	"strings"
	"time"
)

// Progress is observational metadata, never evidence for completion or billing.
type taskProgress struct {
	Percent       *float64  `json:"percent,omitempty"`
	Stage         string    `json:"stage"`
	UpdatedAt     time.Time `json:"updated_at"`
	CacheRequired bool      `json:"cache_required,omitempty"`
}

func upstreamProgress(state string, percent *float64, now time.Time) taskProgress {
	p := taskProgress{Stage: "generating", UpdatedAt: now.UTC()}
	switch strings.ToLower(state) {
	case "queued", "submitted", "pending", "not_start":
		p.Stage = "queued"
	case "reconciling":
		p.Stage = "reconciling"
	}
	if completedUpstream(state) {
		p.Stage = "fetching_result"
	}
	if percent != nil && !math.IsNaN(*percent) && !math.IsInf(*percent, 0) && *percent >= 0 && *percent <= 100 {
		v := *percent
		p.Percent = &v
	}
	return p
}

func (s *Service) recordProgress(ctx context.Context, jobID, state string, percent *float64, cacheRequired bool) {
	if failedUpstream(state) {
		return
	}
	p := upstreamProgress(state, percent, time.Now())
	p.CacheRequired = cacheRequired
	if cacheRequired && p.Stage == "fetching_result" {
		p.Stage, p.Percent = "caching_result", nil
	}
	s.writeProgress(ctx, jobID, p)
}

func (s *Service) writeProgress(ctx context.Context, jobID string, progress taskProgress) {
	if s.DB == nil { // Progress is optional for isolated hosting and test adapters.
		return
	}
	// A short independent timeout leaves most of the refresh budget for the
	// actual result. Before migration 31 the existing generation flow still works.
	work, cancel := context.WithTimeout(ctx, time.Second)
	defer cancel()
	_ = s.updateDispatch(work, func(r repository) error {
		raw, err := json.Marshal(progress)
		if err != nil {
			return err
		}
		return r.recordProgress(work, jobID, raw)
	})
}
