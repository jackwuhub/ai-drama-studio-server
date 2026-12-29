// Command normalize-text-token-prices previews or commits the current text tariff update.
// DATABASE_URL must identify the intended database. The default rolls back.
package main

import (
	"context"
	_ "embed"
	"flag"
	"fmt"
	"os"
	"time"

	"github.com/jackc/pgx/v5"
)

//go:embed normalize.sql
var statement string

func main() {
	apply := flag.Bool("apply", false, "commit changes to the selected database")
	flag.Parse()
	if os.Getenv("DATABASE_URL") == "" {
		fmt.Fprintln(os.Stderr, "DATABASE_URL is required")
		os.Exit(1)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()
	if err := run(ctx, *apply); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}

func run(ctx context.Context, apply bool) error {
	conn, err := pgx.Connect(ctx, os.Getenv("DATABASE_URL"))
	if err != nil {
		return fmt.Errorf("database connection failed")
	}
	defer conn.Close(context.Background())
	tx, err := conn.Begin(ctx)
	if err != nil {
		return err
	}
	defer tx.Rollback(context.Background())
	if _, err = tx.Exec(ctx, statement); err != nil {
		return err
	}
	var count int
	if err = tx.QueryRow(ctx, "SELECT count(*) FROM token_price_changes").Scan(&count); err != nil {
		return err
	}
	if apply {
		if err = tx.Commit(ctx); err != nil {
			return err
		}
		fmt.Printf("Committed %d current text price configurations.\n", count)
	} else {
		if err = tx.Rollback(ctx); err != nil {
			return err
		}
		fmt.Printf("Preview verified %d current text price configurations; rolled back.\n", count)
	}
	return nil
}
