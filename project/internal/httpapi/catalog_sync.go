package httpapi

import (
	"context"
	"errors"
	"log/slog"
	"slices"
	"sync"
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
	RunAICostCatalogSync(ctx, logger, primary, nil, store, "", false)
}

// RunAICostCatalogSync retains primary-only refresh when automatic publication
// is not configured. The configured actor is never inferred from an admin list.
func RunAICostCatalogSync(ctx context.Context, logger *slog.Logger, primary *aicost.Client, exits map[string]CatalogExit, store models.CatalogStore, operator string, actualBillingReady bool) {
	if !store.Available() {
		return
	}
	if operator == "" {
		exits = nil
	}
	clients := aicostCatalogClients(primary, exits)
	if len(clients) == 0 {
		return
	}
	ticker := time.NewTicker(primaryCatalogSyncInterval)
	defer ticker.Stop()
	for ctx.Err() == nil {
		work, cancel := context.WithTimeout(ctx, catalogSyncTimeout)
		observed := refreshObservedCatalogs(work, logger, store, clients, operator != "")
		cancel()
		if operator != "" && len(observed) > 0 && ctx.Err() == nil {
			work, cancel := context.WithTimeout(ctx, time.Minute)
			applyObservedCatalogPrices(work, logger, store, operator, observed, actualBillingReady && len(observed) == len(clients))
			cancel()
		}
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
		}
	}
}

func aicostCatalogClients(primary *aicost.Client, exits map[string]CatalogExit) map[string]upstream.Catalog {
	clients := map[string]upstream.Catalog{}
	if primary != nil {
		clients[models.AICostPrimaryScope] = primary
	}
	names := make([]string, 0, len(exits))
	for name := range exits {
		names = append(names, name)
	}
	slices.Sort(names)
	for _, name := range names {
		exit := exits[name]
		if exit.Scope != "" && exit.Client != nil && clients[exit.Scope] == nil {
			clients[exit.Scope] = exit.Client
		}
	}
	return clients
}

func refreshObservedCatalogs(ctx context.Context, logger *slog.Logger, store models.CatalogStore, clients map[string]upstream.Catalog, quoteEvidence bool) []models.CatalogRepriceSnapshot {
	results := make(chan models.CatalogRepriceSnapshot, len(clients))
	workers := make(chan struct{}, 8)
	var group sync.WaitGroup
	for scope, client := range clients {
		group.Go(func() {
			select {
			case workers <- struct{}{}:
			case <-ctx.Done():
				return
			}
			defer func() { <-workers }()
			if ctx.Err() != nil {
				return
			}
			id, snapshot, err := refreshAICostCatalog(ctx, client, store, scope)
			if quoteEvidence && errors.Is(err, models.ErrCatalogCoverageUnverified) {
				if receipt, receiptErr := store.SaveCoverageQuoteReceipt(ctx, snapshot); receiptErr == nil {
					results <- models.CatalogRepriceSnapshot{Snapshot: snapshot, ReceiptID: receipt, QuoteOnly: true}
					return
				}
			}
			if err != nil {
				if ctx.Err() == nil && !errors.Is(err, models.ErrCatalogSnapshotStale) {
					logger.Warn("AICost catalog refresh failed", "scope", scope, "error", err)
				}
				return
			}
			results <- models.CatalogRepriceSnapshot{Snapshot: snapshot, ReceiptID: id}
		})
	}
	group.Wait()
	close(results)
	var observed []models.CatalogRepriceSnapshot
	for row := range results {
		observed = append(observed, row)
	}
	return observed
}

func applyObservedCatalogPrices(ctx context.Context, logger *slog.Logger, store models.CatalogStore, operator string, observed []models.CatalogRepriceSnapshot, allowWithdrawal bool) {
	scopes := make([]string, 0, len(observed))
	for _, row := range observed {
		scopes = append(scopes, row.Snapshot.SourceScope)
	}
	offerings, err := store.ObservedAICostRepriceOfferings(ctx, scopes)
	if err != nil {
		logger.Warn("AICost price candidates unavailable")
		return
	}
	for _, offering := range offerings {
		if ctx.Err() != nil {
			return
		}
		result, err := store.PublishObservedAICostCatalogPricing(ctx, operator, offering, observed, allowWithdrawal)
		if err != nil {
			logger.Warn("AICost price update failed", "offering_id", offering)
			continue
		}
		if result != nil {
			logger.Info("AICost price updated", "offering_id", offering, "price_version_id", result.PriceVersionID)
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
