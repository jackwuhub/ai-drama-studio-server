// A maintenance-only operation. Pass an explicit, reviewed list of job IDs.
package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"os"
	"time"

	"ai-drama-studio-server/internal/config"
	"ai-drama-studio-server/internal/database"
	"ai-drama-studio-server/internal/jobs"
)

func main() {
	reason := flag.String("reason", "", "audit reason (required)")
	apply := flag.Bool("apply", false, "commit changes to the explicitly listed jobs")
	flag.Parse()
	if !*apply || *reason == "" || flag.NArg() < 1 || flag.NArg() > 50 {
		fmt.Fprintln(os.Stderr, "usage: abort-generation-settlements --apply --reason REASON JOB_ID [JOB_ID ...]")
		os.Exit(2)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	cfg, err := config.Load(os.Getenv)
	if err == nil {
		cfg.DatabaseMinConns, cfg.DatabaseMaxConns = 0, 1
		pool, openErr := database.Open(ctx, cfg)
		err = openErr
		if err == nil {
			err = jobs.New(pool).AbortUnverifiedSettlements(ctx, flag.Args(), *reason)
			pool.Close()
		}
	}
	if err != nil {
		if errors.Is(err, jobs.ErrSettlementNotAbortable) || errors.Is(err, jobs.ErrInvalid) {
			fmt.Fprintln(os.Stderr, err)
		} else {
			fmt.Fprintln(os.Stderr, "settlement termination failed; verify database and recheck all rows before retrying")
		}
		os.Exit(1)
	}
	fmt.Printf("settlements terminated: %d\n", flag.NArg())
}
