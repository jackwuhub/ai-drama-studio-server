package httpapi

import (
	"context"
	"errors"
	"log/slog"
	"time"

	"ai-drama-studio-server/internal/aicost"
	"ai-drama-studio-server/internal/models"
	"ai-drama-studio-server/internal/upstream"
)

const (
	primaryCatalogSyncInterval = 30 * time.Minute
	catalogSyncTimeout         = 20 * time.Second
	catalogNoticeWriteTimeout  = 2 * time.Second
)

// RunPrimaryCatalogSync refreshes the primary catalog at startup and every 30 minutes.
func RunPrimaryCatalogSync(ctx context.Context, logger *slog.Logger, primary *aicost.Client, store models.CatalogStore) {
	if primary == nil || !store.Available() {
		return
	}
	ticker := time.NewTicker(primaryCatalogSyncInterval)
	defer ticker.Stop()
	for ctx.Err() == nil {
		work, cancel := context.WithTimeout(ctx, catalogSyncTimeout)
		_, _, err := refreshAICostCatalog(work, primary, store, models.AICostPrimaryScope)
		cancel()
		if err != nil && ctx.Err() == nil && !errors.Is(err, models.ErrCatalogSnapshotStale) {
			logger.Warn("AICost primary catalog refresh failed", "error", err)
		}
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
		}
	}
}

func refreshAICostCatalog(ctx context.Context, client upstream.Catalog, store models.CatalogStore, scope string) (string, models.Snapshot, error) {
	fetchedAt := time.Now()
	recordFailure := func() {
		// Caller shutdown/cancellation is not an upstream incident. For a fetch
		// deadline, use a short fresh deadline to record the safe scope alert.
		if errors.Is(ctx.Err(), context.Canceled) {
			return
		}
		noticeCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), catalogNoticeWriteTimeout)
		defer cancel()
		// Preserve the original inconsistency/fetch error for the API caller.
		_ = store.RecordCatalogSyncFailure(noticeCtx, scope, fetchedAt)
	}
	raw, err := client.FetchCatalog(ctx)
	if err != nil {
		recordFailure()
		return "", models.Snapshot{}, err
	}
	snapshot, err := models.ImportAICostSnapshot(raw, scope, fetchedAt)
	if err != nil {
		recordFailure()
		return "", models.Snapshot{}, aicost.ErrResponse
	}
	id, err := store.SaveSnapshot(ctx, snapshot)
	if err != nil && !errors.Is(err, models.ErrCatalogSnapshotStale) && !errors.Is(err, models.ErrCatalogCoverageUnverified) {
		recordFailure()
	}
	return id, snapshot, err
}
