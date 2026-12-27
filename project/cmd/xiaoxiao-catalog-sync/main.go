// Sync credential-visible Xiaoxiao IDs and compare successive upstream metadata.
package main

import (
	"context"
	"fmt"
	"os"
	"time"

	"ai-drama-studio-server/internal/config"
	"ai-drama-studio-server/internal/database"
	"ai-drama-studio-server/internal/models"
	"ai-drama-studio-server/internal/xiaoxiao"
)

func main() {
	if err := run(); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}
func run() error {
	if len(os.Args) != 2 || os.Args[1] != "--apply" {
		return fmt.Errorf("usage: xiaoxiao-catalog-sync --apply (writes upstream discovery cache only)")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 25*time.Second)
	defer cancel()
	cfg, err := config.Load(os.Getenv)
	if err != nil {
		return fmt.Errorf("database configuration invalid")
	}
	client, err := xiaoxiao.NewFromEnv("XIAOXIAO_API_KEY")
	if err != nil {
		return fmt.Errorf("Xiaoxiao credential not configured")
	}
	startedAt := time.Now()
	ids, err := client.FetchModelIDs(ctx)
	if err != nil {
		return fmt.Errorf("model ID lookup failed: %w", err)
	}
	catalog, err := client.FetchCatalog(ctx)
	if err != nil {
		return fmt.Errorf("upstream catalog lookup failed: %w", err)
	}
	pool, err := database.Open(ctx, cfg)
	if err != nil {
		return fmt.Errorf("database connection failed")
	}
	defer pool.Close()
	result, err := models.NewCatalogStore(pool).ObserveXiaoxiaoUpstreamCatalog(ctx, ids, catalog, startedAt)
	if err != nil {
		return fmt.Errorf("upstream catalog observation failed: %w", err)
	}
	fmt.Printf("Xiaoxiao model IDs: %d, added %d, removed %d; no generation submitted\n", len(result.IDs), len(result.Added), len(result.Removed))
	return nil
}
