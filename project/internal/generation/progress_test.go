package generation

import (
	"math"
	"testing"
	"time"
)

func TestUpstreamProgressDoesNotInventPercent(t *testing.T) {
	now := time.Now()
	for _, state := range []string{"running", "completed", "queued"} {
		if p := upstreamProgress(state, nil, now); p.Percent != nil || !p.UpdatedAt.Equal(now) {
			t.Fatalf("invented progress: %+v", p)
		}
	}
	for _, invalid := range []float64{-1, 101, math.NaN(), math.Inf(1)} {
		if upstreamProgress("running", &invalid, now).Percent != nil {
			t.Fatal("accepted invalid percent")
		}
	}
	zero := 0.0
	if p := upstreamProgress("queued", &zero, now); p.Stage != "queued" || p.Percent == nil || *p.Percent != 0 {
		t.Fatalf("lost zero: %+v", p)
	}
	if p := upstreamProgress("completed", nil, now); p.Stage != "fetching_result" {
		t.Fatalf("wrong phase: %+v", p)
	}
	if p := upstreamProgress("reconciling", nil, now); p.Stage != "reconciling" || p.Percent != nil {
		t.Fatalf("billing wait must not claim generation percentage: %+v", p)
	}
}
