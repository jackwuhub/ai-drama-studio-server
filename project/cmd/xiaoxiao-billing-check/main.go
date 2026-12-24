// xiaoxiao-billing-check performs read-only checks on the configured panel.
// It never prints tokens, request identifiers, log rows, or account amounts.
package main

import (
	"context"
	"fmt"
	"os"
	"time"

	"ai-drama-studio-server/internal/xiaoxiao"
)

func main() {
	if len(os.Args) != 1 && len(os.Args) != 3 {
		fmt.Fprintln(os.Stderr, "usage: xiaoxiao-billing-check [request-id upstream-model] (configure XIAOXIAO_PANEL_TOKEN in a protected environment)")
		os.Exit(2)
	}
	client, err := xiaoxiao.NewPanelClient(os.Getenv("XIAOXIAO_PANEL_TOKEN"))
	if err != nil {
		fmt.Fprintln(os.Stderr, "panel credential missing or invalid")
		os.Exit(2)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 12*time.Second)
	defer cancel()
	if len(os.Args) == 3 {
		evidence, err := client.BillingConsumption(ctx, os.Args[1], os.Args[2])
		if err != nil || evidence.Source != xiaoxiao.BillingEvidenceLog || evidence.BillingSource != "wallet" {
			fmt.Fprintln(os.Stderr, "exact wallet consumption record could not be verified")
			os.Exit(1)
		}
		fmt.Println("GET /api/log/self: exact wallet consumption record verified")
	} else {
		if err := client.VerifyBillingAccess(ctx); err != nil {
			fmt.Fprintln(os.Stderr, "panel consumption-log access or response validation failed")
			os.Exit(1)
		}
		fmt.Println("GET /api/log/self: authenticated read passed")
	}
	status, err := client.BillingStatus(ctx)
	if _, valid := status.CNYQuotaFactor(); err != nil || !valid {
		fmt.Fprintln(os.Stderr, "panel CNY conversion check failed")
		os.Exit(1)
	}
	fmt.Println("Panel CNY conversion: verified; no paid request or settlement performed")
}
