// db-inspect performs read-only, bounded checks against the configured RDS.
// It intentionally cannot run migrations or mutate business data.
package main

import (
	"context"
	"fmt"
	"os"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
)

func main() {
	url := os.Getenv("DATABASE_URL")
	if url == "" {
		fmt.Fprintln(os.Stderr, "DATABASE_URL required")
		os.Exit(1)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 12*time.Second)
	defer cancel()
	cfg, err := pgxpool.ParseConfig(url)
	if err != nil {
		fmt.Fprintln(os.Stderr, "invalid database configuration")
		os.Exit(1)
	}
	cfg.MinConns = 0
	cfg.MaxConns = 1
	cfg.ConnConfig.ConnectTimeout = 5 * time.Second
	cfg.ConnConfig.RuntimeParams["default_transaction_read_only"] = "on"
	cfg.ConnConfig.RuntimeParams["statement_timeout"] = "5000"
	pool, err := pgxpool.NewWithConfig(ctx, cfg)
	if err != nil {
		fmt.Fprintln(os.Stderr, "database unavailable")
		os.Exit(1)
	}
	defer pool.Close()
	var db string
	var version int64
	var tables, published, reviews, users, operators, jobs, quotes int64
	err = pool.QueryRow(ctx, `SELECT current_database(),
		(SELECT COALESCE(max(version),0) FROM public.schema_migrations),
		(SELECT count(*) FROM information_schema.tables WHERE table_schema='public' AND table_type='BASE TABLE'),
		(SELECT count(*) FROM public.model_offerings WHERE status='published'),
		CASE WHEN to_regclass('public.model_publication_reviews') IS NULL THEN 0 ELSE 1 END,
		(SELECT count(*) FROM public.users), (SELECT count(*) FROM public.operators),
		(SELECT count(*) FROM public.generation_jobs), (SELECT count(*) FROM public.quotes)`).
		Scan(&db, &version, &tables, &published, &reviews, &users, &operators, &jobs, &quotes)
	if err != nil {
		fmt.Fprintln(os.Stderr, "read-only schema inspection failed")
		os.Exit(1)
	}
	// Counts only: no credentials, users, costs, raw catalog or SQL errors.
	fmt.Printf("database=%s migration_max=%d public_tables=%d published_models=%d review_table=%d users=%d operators=%d jobs=%d quotes=%d\n", db, version, tables, published, reviews, users, operators, jobs, quotes)
}
