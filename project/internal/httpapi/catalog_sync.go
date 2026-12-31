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
	catalogSyncTimeout = 20 * time.Second
)

// SyncXiaoxiaoCatalog performs one observation for the shared scheduler.
func SyncXiaoxiaoCatalog(ctx context.Context, logger *slog.Logger, client *xiaoxiao.Client, store models.CatalogStore, observers ...func(models.XiaoxiaoModelIDs)) {
	if client == nil || !store.Available() {
		return
	}
	startedAt := time.Now()
	work, cancel := context.WithTimeout(ctx, catalogSyncTimeout)
	defer cancel()
	ids, err := client.FetchModelIDs(work)
	if err == nil {
		var catalog []byte
		catalog, err = client.FetchCatalog(work)
		if err == nil {
			var result models.XiaoxiaoModelIDs
			result, err = store.ObserveXiaoxiaoUpstreamCatalog(work, ids, catalog, startedAt)
			if err == nil && len(observers) > 0 && observers[0] != nil {
				observers[0](result)
			}
		}
	}
	if err != nil && ctx.Err() == nil && !errors.Is(err, models.ErrCatalogSnapshotStale) {
		logger.Warn("upstream catalog refresh failed", "scope", models.XiaoxiaoCatalogScope, "error", err)
	}
}
