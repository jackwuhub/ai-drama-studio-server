package httpapi

import (
	"context"
	"errors"
	"log/slog"
	"time"

	"ai-drama-studio-server/internal/models"
	"ai-drama-studio-server/internal/xiaoxiao"
)

const (
	xiaoxiaoCatalogSyncInterval = 30 * time.Minute
	catalogSyncTimeout          = 20 * time.Second
)

// RunXiaoxiaoCatalogSync compares successive upstream observations only.
func RunXiaoxiaoCatalogSync(ctx context.Context, logger *slog.Logger, client *xiaoxiao.Client, store models.CatalogStore) {
	if client == nil || !store.Available() {
		return
	}
	ticker := time.NewTicker(xiaoxiaoCatalogSyncInterval)
	defer ticker.Stop()
	for ctx.Err() == nil {
		startedAt := time.Now()
		work, cancel := context.WithTimeout(ctx, catalogSyncTimeout)
		ids, err := client.FetchModelIDs(work)
		if err == nil {
			var catalog []byte
			catalog, err = client.FetchCatalog(work)
			if err == nil {
				_, err = store.ObserveXiaoxiaoUpstreamCatalog(work, ids, catalog, startedAt)
			}
		}
		cancel()
		if err != nil && ctx.Err() == nil && !errors.Is(err, models.ErrCatalogSnapshotStale) {
			logger.Warn("upstream catalog refresh failed", "scope", models.XiaoxiaoCatalogScope, "error", err)
		}
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
		}
	}
}
