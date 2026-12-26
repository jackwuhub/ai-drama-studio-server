package generation

import (
	"context"
	"encoding/json"
	"log/slog"
	"sync"
	"time"

	"ai-drama-studio-server/internal/media"
	"ai-drama-studio-server/internal/tempassets"
)

// RunResultCache materializes new media observations independently of billing.
// The database is the durable queue, so a restart resumes unfinished copies.
func (s *Service) RunResultCache(ctx context.Context, logger *slog.Logger) {
	if s == nil || s.ResultAssets == nil || s.DB == nil {
		return
	}
	type item struct{ owner, job string }
	queue := make(chan item, 2)
	var mu sync.Mutex
	active := map[string]bool{}
	retry := map[string]time.Time{}
	var workers sync.WaitGroup
	for i := 0; i < 2; i++ {
		workers.Add(1)
		go func() {
			defer workers.Done()
			for task := range queue {
				work, cancel := context.WithTimeout(ctx, 10*time.Minute)
				err := s.cacheResult(media.WithStorageDownload(work), task.owner, task.job)
				cancel()
				mu.Lock()
				delete(active, task.job)
				if err != nil {
					retry[task.job] = time.Now().Add(time.Minute)
				} else {
					delete(retry, task.job)
				}
				mu.Unlock()
				if err != nil && ctx.Err() == nil {
					logger.Warn("generation result storage retry", "job_id", task.job)
				}
			}
		}()
	}
	defer func() { close(queue); workers.Wait() }()
	tick := time.NewTicker(10 * time.Second)
	defer tick.Stop()
	for ctx.Err() == nil {
		tasks, err := s.pendingResultCache(ctx)
		if err != nil && ctx.Err() == nil {
			logger.Warn("generation result storage scan failed")
		}
		for _, task := range tasks {
			mu.Lock()
			skip := active[task.job] || time.Now().Before(retry[task.job])
			if !skip {
				active[task.job] = true
			}
			mu.Unlock()
			if skip {
				continue
			}
			select {
			case queue <- item{task.owner, task.job}:
			case <-ctx.Done():
				return
			}
		}
		select {
		case <-ctx.Done():
			return
		case <-tick.C:
		}
	}
}

func (s *Service) cacheResult(ctx context.Context, owner, job string) error {
	d, err := s.lookup(ctx, owner, "", job, true)
	if err != nil {
		return err
	}
	var o observedGeneration
	if err = json.Unmarshal(d.Observation, &o); err != nil {
		return err
	}
	if !o.CacheRequired || o.LocalResult != "" {
		return nil
	}
	data, typ, err := s.contentForDispatch(ctx, d)
	if err != nil {
		return err
	}
	assets, err := s.ResultAssets.PutBatch(ctx, owner, job, []tempassets.Upload{{Field: "result", MIME: typ, Data: data}})
	if err != nil {
		return err
	}
	asset := assets[0]
	err = s.updateDispatch(ctx, func(r repository) error {
		return r.saveCachedResult(ctx, d.CallID, asset.URL, asset.ExpiresAt)
	})
	if err != nil {
		clean, cancel := context.WithTimeout(context.WithoutCancel(ctx), 10*time.Second)
		defer cancel()
		_ = s.ResultAssets.Discard(clean, []string{asset.ID})
	}
	return err
}
