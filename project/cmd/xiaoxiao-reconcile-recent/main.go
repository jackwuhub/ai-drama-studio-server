// Reconcile existing Xiaoxiao statements from the last 20 minutes.
// No generation requests are made. Use --apply to enable settlement writes.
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
	"ai-drama-studio-server/internal/models"
	"ai-drama-studio-server/internal/xiaoxiao"
)

func main() {
	apply := flag.Bool("apply", false, "write verified statements and wallet differences")
	requestID := flag.String("request-id", "", "check one exact existing request instead of the 20-minute window")
	flag.Parse()
	cfg, err := config.Load(os.Getenv)
	if err != nil {
		fmt.Fprintln(os.Stderr, "invalid configuration")
		os.Exit(1)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Minute)
	defer cancel()
	pool, err := database.Open(ctx, cfg)
	if err != nil {
		fmt.Fprintln(os.Stderr, "database unavailable")
		os.Exit(1)
	}
	defer pool.Close()
	panel, err := xiaoxiao.NewPanelClient(os.Getenv("XIAOXIAO_PANEL_TOKEN"))
	if err != nil {
		fmt.Fprintln(os.Stderr, "panel credential unavailable")
		os.Exit(1)
	}
	service := generation.Service{DB: pool, Exits: map[string]generation.UpstreamClients{
		models.XiaoxiaoCatalogScope: {XiaoxiaoStatement: panel},
	}}
	var result generation.RecentStatementReport
	if *requestID != "" {
		result, err = service.ReconcileXiaoxiaoStatementForRequest(ctx, *requestID, *apply)
	} else {
		result, err = service.ReconcileRecentXiaoxiaoStatements(ctx, *apply)
	}
	fmt.Printf("apply=%t since=%s until=%s total=%d text=%d images=%d videos=%d already_confirmed=%d refreshed=%d confirmed=%d no_request=%d legacy=%d unavailable=%d failed=%d\n",
		*apply, result.Since.Format(time.RFC3339), result.Until.Format(time.RFC3339), result.Total, result.Text, result.Images, result.Videos, result.AlreadyConfirmed, result.Refreshed, result.Confirmed, result.NoRequest, result.Legacy, result.Unavailable, result.Failed)
	if err != nil {
		fmt.Fprintln(os.Stderr, "reconciliation interrupted")
		os.Exit(1)
	}
	if result.Failed+result.Unavailable > 0 {
		os.Exit(2)
	}
}
