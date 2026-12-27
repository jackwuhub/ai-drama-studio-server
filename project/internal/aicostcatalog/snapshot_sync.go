package aicostcatalog

import (
	"context"
	"errors"
	"log/slog"
	"time"

	"ai-drama-studio-server/internal/upstream"
)

const (
	candidateSyncInterval = 30 * time.Minute
	candidateSyncTimeout  = 20 * time.Second
)

type snapshotWriter interface {
	save(context.Context, Snapshot) error
}

// Run pulls once immediately, then every 30 minutes until the API shuts down.
// It uses only the configured client's read-only catalog endpoints.
func (s *Snapshots) Run(ctx context.Context, logger *slog.Logger, source upstream.Catalog) {
	ticker := time.NewTicker(candidateSyncInterval)
	defer ticker.Stop()
	runSnapshotSync(ctx, logger, source, s, ticker.C)
}

func runSnapshotSync(ctx context.Context, logger *slog.Logger, source upstream.Catalog, store snapshotWriter, ticks <-chan time.Time) {
	for ctx.Err() == nil {
		if err := refreshSnapshot(ctx, source, store); err != nil && ctx.Err() == nil {
			// Only sanitized stage labels are returned by refreshSnapshot.
			logger.Warn("AICost candidate snapshot refresh failed", "stage", err.Error())
		}
		select {
		case <-ctx.Done():
			return
		case <-ticks:
		}
	}
}

func refreshSnapshot(ctx context.Context, source upstream.Catalog, store snapshotWriter) error {
	observedAt := time.Now().UTC()
	work, cancel := context.WithTimeout(ctx, candidateSyncTimeout)
	defer cancel()
	ids, err := source.FetchModelIDs(work)
	if err != nil {
		return errors.New("visibility")
	}
	raw, err := source.FetchCatalog(work)
	if err != nil {
		return errors.New("distributor")
	}
	candidates, err := Build(ids, raw)
	if err != nil {
		return errors.New("classification")
	}
	if err := store.save(work, Snapshot{ObservedAt: observedAt, Candidates: candidates}); err != nil {
		return errors.New("storage")
	}
	return nil
}
