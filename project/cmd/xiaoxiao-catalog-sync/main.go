// Sync Xiaoxiao's public directory without a generation credential. Never submits a task.
package main

import (
	"context"
	"fmt"
	"io"
	"net/http"
	"os"
	"time"

	"ai-drama-studio-server/internal/config"
	"ai-drama-studio-server/internal/database"
	"ai-drama-studio-server/internal/models"
)

func main() {
	if err := run(); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}

func run() error {
	if len(os.Args) != 2 || os.Args[1] != "--apply" {
		return fmt.Errorf("usage: xiaoxiao-catalog-sync --apply (writes directory and pricing observations)")
	}
	ctx, stop := context.WithTimeout(context.Background(), 25*time.Second)
	defer stop()
	cfg, err := config.Load(os.Getenv)
	if err != nil {
		return fmt.Errorf("database configuration invalid")
	}
	const endpoint = "https://api.xiaoxiao.lat/v1/models/catalog"
	const limit = 4 << 20
	client := http.Client{Timeout: 12 * time.Second, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, endpoint, nil)
	if err != nil {
		return fmt.Errorf("build public directory request")
	}
	fetchedAt := time.Now()
	res, err := client.Do(req)
	if err != nil {
		return fmt.Errorf("public directory request failed")
	}
	defer res.Body.Close()
	if res.StatusCode != http.StatusOK {
		return fmt.Errorf("public directory HTTP status %d", res.StatusCode)
	}
	raw, err := io.ReadAll(io.LimitReader(res.Body, limit+1))
	if err != nil || len(raw) > limit {
		return fmt.Errorf("could not read bounded public directory")
	}
	evidence, err := models.ParseXiaoxiaoPriceEvidence(raw)
	if err != nil {
		return fmt.Errorf("public directory price validation failed")
	}
	snapshot, err := models.ImportXiaoxiaoSnapshot(raw, models.XiaoxiaoCatalogScope, fetchedAt)
	if err != nil || len(snapshot.Models) == 0 || len(snapshot.Models) != len(evidence) {
		return fmt.Errorf("public directory model coverage validation failed")
	}
	pool, err := database.Open(ctx, cfg)
	if err != nil {
		return fmt.Errorf("database connection failed")
	}
	defer pool.Close()
	store := models.NewCatalogStore(pool)
	id, err := store.SaveSnapshot(ctx, snapshot)
	if err != nil {
		return fmt.Errorf("directory snapshot save failed: %w", err)
	}
	if err := store.ApplyXiaoxiaoCatalogPrices(ctx, id, snapshot, raw); err != nil {
		return fmt.Errorf("directory snapshot saved, but price observations were not applied")
	}
	fmt.Printf("Xiaoxiao directory synced: %d models; snapshot %s; no generation submitted\n", len(snapshot.Models), id)
	return nil
}
