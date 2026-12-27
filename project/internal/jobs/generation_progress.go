package jobs

import (
	"encoding/json"
	"math"
	"time"
)

// GenerationProgress is a closed projection, never an upstream response blob.
// Percent is local to the stage; a missing value means it cannot be measured.
type GenerationProgress struct {
	Percent       *float64  `json:"percent,omitempty"`
	Stage         string    `json:"stage,omitempty"`
	UpdatedAt     time.Time `json:"updated_at"`
	CacheRequired bool      `json:"cache_required,omitempty"`
}

func generationProgress(raw []byte) *GenerationProgress {
	if len(raw) == 0 || len(raw) > 1024 {
		return nil
	}
	var p GenerationProgress
	if json.Unmarshal(raw, &p) != nil || p.UpdatedAt.IsZero() || p.UpdatedAt.Year() < 1 || p.UpdatedAt.Year() > 9999 {
		return nil
	}
	if p.Percent != nil && (math.IsNaN(*p.Percent) || math.IsInf(*p.Percent, 0) || *p.Percent < 0 || *p.Percent > 100) {
		return nil
	}
	switch p.Stage {
	case "", "queued", "generating", "fetching_result", "reconciling":
	case "caching_result":
		p.CacheRequired = true
	case "caching_retry":
		p.CacheRequired, p.Percent = true, nil
	default:
		return nil
	}
	if p.Percent == nil && p.Stage == "" {
		return nil
	}
	p.UpdatedAt = p.UpdatedAt.UTC()
	return &p
}
