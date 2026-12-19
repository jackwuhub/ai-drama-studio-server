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
	Percent   *float64  `json:"percent,omitempty"`
	Stage     string    `json:"stage"`
	UpdatedAt time.Time `json:"updated_at"`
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

func (s *Service) recordProgress(ctx context.Context, jobID, state string, percent *float64) {
	if failedUpstream(state) {
		return
	}
	// A short independent timeout leaves most of the refresh budget for the
	// actual result. Before migration 31 the existing generation flow still works.
	work, cancel := context.WithTimeout(ctx, time.Second)
	defer cancel()
	_ = s.updateDispatch(work, func(r repository) error {
		raw, err := json.Marshal(upstreamProgress(state, percent, time.Now()))
		if err != nil {
			return err
		}
		return r.recordProgress(work, jobID, raw)
	})
}
