package generation

import (
	"context"
	"sync"
	"time"
)

// Report observation only. A completed download is not yet a delivered result:
// validation, filesystem publication and the final database update still apply.
func (s *Service) cacheProgress(ctx context.Context, job string, percent *float64) {
	s.writeProgress(ctx, job, taskProgress{Stage: "caching_result", CacheRequired: true, Percent: percent, UpdatedAt: time.Now().UTC()})
}

func (s *Service) retryCacheProgress(ctx context.Context, job string) {
	work, cancel := context.WithTimeout(context.WithoutCancel(ctx), time.Second)
	defer cancel()
	s.writeProgress(work, job, taskProgress{Stage: "caching_retry", CacheRequired: true, UpdatedAt: time.Now().UTC()})
}

type cacheTransfer struct{ downloaded, total int64 }

type cacheProgressReporter struct {
	mu        sync.Mutex
	parts     []cacheTransfer
	last      time.Time
	lastKnown bool
	publish   func(*float64)
}

func (r *cacheProgressReporter) update(i int, downloaded, total int64) {
	r.mu.Lock()
	defer r.mu.Unlock()
	restarted := downloaded < r.parts[i].downloaded
	r.parts[i] = cacheTransfer{downloaded, total}
	p := cacheTransferPercent(r.parts)
	now := time.Now()
	known := p != nil
	if !known && !r.lastKnown || !restarted && known == r.lastKnown && now.Sub(r.last) < time.Second {
		return
	}
	r.last, r.lastKnown = now, known
	r.publish(p)
}

func cacheTransferPercent(parts []cacheTransfer) *float64 {
	var downloaded, total float64
	for _, part := range parts {
		if part.total <= 0 || part.downloaded < 0 || part.downloaded > part.total {
			return nil
		}
		downloaded += float64(part.downloaded)
		total += float64(part.total)
	}
	if total == 0 || downloaded == 0 {
		return nil
	}
	percent := downloaded / total * 100
	return &percent
}
