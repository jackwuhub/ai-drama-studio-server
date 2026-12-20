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
	primaryCatalogSyncInterval = time.Hour
	catalogSyncTimeout         = 20 * time.Second
)

// RunPrimaryCatalogSync refreshes the primary catalog at startup and then hourly.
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
	raw, err := client.FetchCatalog(ctx)
	if err != nil {
		return "", models.Snapshot{}, err
	}
	snapshot, err := models.ImportAICostSnapshot(raw, scope, fetchedAt)
	if err != nil {
		return "", models.Snapshot{}, aicost.ErrResponse
	}
	id, err := store.SaveSnapshot(ctx, snapshot)
	return id, snapshot, err
}
