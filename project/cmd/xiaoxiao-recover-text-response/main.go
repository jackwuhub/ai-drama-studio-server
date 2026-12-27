// Recover the saved response of one Xiaoxiao text task. Never sends a new request.
package main

import (
	"context"
	"flag"
	"fmt"
	"os"
	"time"

	"ai-drama-studio-server/internal/config"
	"ai-drama-studio-server/internal/database"
	"ai-drama-studio-server/internal/generation"
)

func main() {
	job := flag.String("job-id", "", "exact platform job UUID (required)")
	apply := flag.Bool("apply", false, "write a missing frozen response charge")
	flag.Parse()
	if *job == "" || flag.NArg() != 0 {
		flag.Usage()
		os.Exit(2)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	cfg, err := config.Load(os.Getenv)
	if err != nil {
		fmt.Fprintln(os.Stderr, "invalid database configuration")
		os.Exit(1)
	}
	pool, err := database.Open(ctx, cfg)
	if err != nil {
		fmt.Fprintln(os.Stderr, "database unavailable")
		os.Exit(1)
	}
	defer pool.Close()
	status, err := (&generation.Service{DB: pool}).RecoverXiaoxiaoTextResponse(ctx, *job, *apply)
	if err != nil {
		fmt.Fprintln(os.Stderr, "response recovery failed or job not eligible")
		os.Exit(1)
	}
	fmt.Printf("apply=%t status=%s\n", *apply, status)
}
