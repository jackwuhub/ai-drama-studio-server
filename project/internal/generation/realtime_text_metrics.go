package generation

import (
	"sync"
	"time"
)

const realtimeMetricsWindow = 300 // one bucket per second, including the current second

type RealtimeTextDispatchSnapshot struct {
	Enabled     bool   `json:"enabled"`
	Waiting     int    `json:"waiting"`
	Admitted5m  uint64 `json:"admitted_5m"`
	Throttled5m uint64 `json:"throttled_5m"`
}

type realtimeTextBucket struct {
	second              int64
	admitted, throttled uint64
}

type realtimeTextMetrics struct {
	mu      sync.Mutex
	buckets [realtimeMetricsWindow]realtimeTextBucket
}

func (m *realtimeTextMetrics) record(now time.Time, admitted bool) {
	m.mu.Lock()
	defer m.mu.Unlock()
	second := now.Unix()
	i := (second%realtimeMetricsWindow + realtimeMetricsWindow) % realtimeMetricsWindow
	b := &m.buckets[i]
	if b.second > second {
		return
	}
	if b.second != second {
		*b = realtimeTextBucket{second: second}
	}
	if admitted {
		b.admitted++
	} else {
		b.throttled++
	}
}

func (m *realtimeTextMetrics) counts(now time.Time) (admitted, throttled uint64) {
	m.mu.Lock()
	defer m.mu.Unlock()
	second := now.Unix()
	for _, b := range m.buckets {
		if b.second <= second && second-b.second < realtimeMetricsWindow {
			admitted += b.admitted
			throttled += b.throttled
		}
	}
	return
}

// RealtimeTextDispatch is a local API-process snapshot, not the durable async queue.
func (s *Service) RealtimeTextDispatch(now time.Time) RealtimeTextDispatchSnapshot {
	if s == nil || s.AsyncText == nil || s.AsyncText.Quota == nil {
		return RealtimeTextDispatchSnapshot{}
	}
	out := RealtimeTextDispatchSnapshot{Enabled: true}
	s.realtimeTextQueues.Range(func(_, value any) bool {
		out.Waiting += len(value.(*realtimeTextQueue).pending)
		return true
	})
	out.Admitted5m, out.Throttled5m = s.realtimeTextMetrics.counts(now)
	return out
}
