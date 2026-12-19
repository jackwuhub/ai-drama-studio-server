package tempassets

import (
	"context"
	"log/slog"
	"time"
)

func (s *Store) Run(ctx context.Context, logger *slog.Logger, state JobState) {
	if s == nil {
		return
	}
	tick := time.NewTicker(time.Minute)
	defer tick.Stop()
	for ctx.Err() == nil {
		work, cancel := context.WithTimeout(ctx, 15*time.Second)
		n, err := s.Sweep(work, state)
		cancel()
		if err != nil && ctx.Err() == nil {
			logger.Warn("temporary input cleanup incomplete")
		}
		if n > 0 {
			logger.Info("temporary inputs removed", "files", n)
		}
		select {
		case <-ctx.Done():
			return
		case <-tick.C:
		}
	}
}
