// Finalize explicitly listed historical Xiaoxiao text orders with prior cost audits.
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
	"ai-drama-studio-server/internal/xiaoxiao"
)

func main() {
	apply := flag.Bool("apply", false, "post only the verified difference and record exact evidence")
	flag.Parse()
	if flag.NArg() == 0 || flag.NArg() > 50 {
		flag.Usage()
		os.Exit(2)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Minute)
	defer cancel()
	cfg, err := config.Load(os.Getenv)
	if err != nil {
		fail("database_configuration_invalid")
	}
	pool, err := database.Open(ctx, cfg)
	if err != nil {
		fail("database_unavailable")
	}
	defer pool.Close()
	panel, err := xiaoxiao.NewPanelClient(os.Getenv("XIAOXIAO_PANEL_TOKEN"))
	if err != nil {
		fail("panel_unconfigured")
	}
	factor, err := panel.VerifiedQuotaPerCNY(ctx)
	if err != nil {
		fail("panel_conversion_unverified")
	}
	s := &generation.Service{DB: pool}
	for _, id := range flag.Args() {
		work, stop := context.WithTimeout(ctx, 15*time.Second)
		status, err := s.FinalizeAuditedXiaoxiaoLegacyText(work, id, factor, panel, *apply)
		stop()
		if err != nil {
			fmt.Fprintln(os.Stderr, "unverified_or_failed", id)
			os.Exit(1)
		}
		fmt.Printf("apply=%t job=%s status=%s\n", *apply, id, status)
		if status == "ineligible" {
			os.Exit(1)
		}
	}
}

func fail(status string) { fmt.Fprintln(os.Stderr, status); os.Exit(1) }
