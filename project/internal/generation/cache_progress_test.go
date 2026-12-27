package generation

import (
	"testing"
	"time"
)

func TestCacheTransferPercentUsesAllKnownBytes(t *testing.T) {
	tests := []struct {
		name  string
		parts []cacheTransfer
		want  float64
	}{
		{"weighted batch", []cacheTransfer{{60, 100}, {0, 200}}, 20},
		{"restarted transfer", []cacheTransfer{{0, 100}, {50, 100}}, 25},
		{"unknown length", []cacheTransfer{{60, 100}, {40, -1}}, -1},
		{"unstarted part", []cacheTransfer{{60, 100}, {}}, -1},
		{"known length without bytes", []cacheTransfer{{0, 100}}, -1},
		{"inconsistent total", []cacheTransfer{{120, 100}}, -1},
		{"fully read", []cacheTransfer{{100, 100}}, 100},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := cacheTransferPercent(tt.parts)
			if tt.want < 0 && got != nil || tt.want >= 0 && (got == nil || *got != tt.want) {
				t.Fatalf("cache transfer = %v, want %v", got, tt.want)
			}
		})
	}
}

func TestCacheProgressReporterClearsUnknownAndThrottlesWrites(t *testing.T) {
	var reports []float64
	r := cacheProgressReporter{parts: make([]cacheTransfer, 1), publish: func(p *float64) {
		if p == nil {
			reports = append(reports, -1)
			return
		}
		reports = append(reports, *p)
	}}
	r.update(0, 0, -1)
	r.update(0, 20, 100)
	r.update(0, 21, 100)
	r.update(0, 30, -1)
	r.update(0, 5, 100)
	if len(reports) != 3 || reports[0] != 20 || reports[1] != -1 || reports[2] != 5 {
		t.Fatalf("reports = %v", reports)
	}
}

func TestVideoTransferBudgetScalesAndIsBounded(t *testing.T) {
	for size, want := range map[int64]time.Duration{
		-1:        6 * time.Minute,
		3 << 20:   96 * time.Second,
		100 << 20: 290 * time.Second,
		256 << 20: 7 * time.Minute,
	} {
		if got := videoTransferBudget(size); got != want {
			t.Errorf("size %d: %v want %v", size, got, want)
		}
	}
}
