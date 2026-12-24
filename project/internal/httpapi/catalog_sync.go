package httpapi

import (
	"context"
	"errors"
	"log/slog"
	"time"

	"ai-drama-studio-server/internal/models"
	"ai-drama-studio-server/internal/upstream"
	"ai-drama-studio-server/internal/xiaoxiao"
)

const (
	xiaoxiaoCatalogSyncInterval = 30 * time.Minute
	catalogSyncTimeout          = 20 * time.Second
	catalogNoticeWriteTimeout   = 2 * time.Second
)

// RunXiaoxiaoCatalogSync refreshes the active catalog at startup and every 30 minutes.
func RunXiaoxiaoCatalogSync(ctx context.Context, logger *slog.Logger, client *xiaoxiao.Client, store models.CatalogStore) {
	if client == nil || !store.Available() {
		return
	}
	ticker := time.NewTicker(xiaoxiaoCatalogSyncInterval)
	defer ticker.Stop()
	for ctx.Err() == nil {
		work, cancel := context.WithTimeout(ctx, catalogSyncTimeout)
		_, _, err := refreshXiaoxiaoCatalog(work, client, store)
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

func refreshXiaoxiaoCatalog(ctx context.Context, client upstream.Catalog, store models.CatalogStore) (string, models.Snapshot, error) {
	const scope = models.XiaoxiaoCatalogScope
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
	if _, err := models.ParseXiaoxiaoPriceEvidence(raw); err != nil {
		recordFailure()
		return "", models.Snapshot{}, xiaoxiao.ErrResponse
	}
	snapshot, err := models.ImportXiaoxiaoSnapshot(raw, scope, fetchedAt)
	if err != nil {
		recordFailure()
		return "", models.Snapshot{}, xiaoxiao.ErrResponse
	}
	id, err := store.SaveSnapshot(ctx, snapshot)
	if err == nil {
		err = store.ApplyXiaoxiaoCatalogPrices(ctx, id, snapshot, raw)
	}
	if err != nil && !errors.Is(err, models.ErrCatalogSnapshotStale) && !errors.Is(err, models.ErrCatalogCoverageUnverified) {
		recordFailure()
	}
	return id, snapshot, err
}
