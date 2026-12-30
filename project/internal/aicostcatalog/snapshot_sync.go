package aicostcatalog

import (
	"context"
	"errors"
	"log/slog"
	"time"

	"ai-drama-studio-server/internal/upstream"
)

const (
	candidateSyncTimeout = 20 * time.Second
)

type snapshotWriter interface {
	save(context.Context, Snapshot) error
}

// Sync refreshes the catalog once. The shared scheduler controls its cadence.
func (s *Snapshots) Sync(ctx context.Context, logger *slog.Logger, source upstream.Catalog) {
	if err := refreshSnapshot(ctx, source, s); err != nil && ctx.Err() == nil {
		logger.Warn("AICost candidate snapshot refresh failed", "stage", err.Error())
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
