// aicost-usage-check is an opt-in, read-only ledger reconciliation. It never
// creates a generation request or reads local configuration files.
// Example: AICOST_USAGE_CHECK_RUN=1 AICOST_REQUEST_ID=<id> AICOST_TEST_MODEL=<model> AICOST_TOKEN=<secret> go run ./cmd/aicost-usage-check
// Set AICOST_EXPECTED_USD to compare the charge to an independently calculated price.
package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"math/big"
	"os"
	"time"

	"ai-drama-studio-server/internal/aicosttest"
)

var errDisabled = errors.New("AICost usage check disabled or parameters missing")
var errCheck = errors.New("AICost usage check failed (details redacted)")

// usageClient deliberately exposes only the ledger's read-only operation.
type usageClient interface {
	ReconcileUsage(context.Context, string, string) (aicosttest.UsageSummary, error)
}

func main() {
	if err := run(context.Background(), os.Getenv, func(token string) (usageClient, error) {
		return aicosttest.NewClient(token)
	}, os.Stdout); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}

// The factory exists only to allow offline tests; production pins the client
// to NewClient, whose ReconcileUsage sends GET and caps pagination at ten pages.
func run(ctx context.Context, getenv func(string) string, newClient func(string) (usageClient, error), output io.Writer) error {
	if getenv("AICOST_USAGE_CHECK_RUN") != "1" {
		return errDisabled
	}
	requestID, model, token := getenv("AICOST_REQUEST_ID"), getenv("AICOST_TEST_MODEL"), getenv("AICOST_TOKEN")
	if requestID == "" || model == "" || token == "" {
		return errDisabled
	}
	if ctx == nil {
		return errCheck
	}
	var expected *big.Rat
	if value := getenv("AICOST_EXPECTED_USD"); value != "" {
		var ok bool
		expected, ok = new(big.Rat).SetString(value)
		if !ok || expected.Sign() < 0 {
			return errCheck
		}
	}
	client, err := newClient(token)
	if err != nil || client == nil {
		return errCheck
	}
	requestCtx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	result, err := client.ReconcileUsage(requestCtx, requestID, model)
	if err != nil || result.USD == nil || result.USD.Sign() < 0 || result.LogCount < 1 {
		return errCheck
	}
	// Six decimals are printed only when they are mathematically exact. A
	// fraction preserves all other values rather than rounding a charge.
	amount := result.USD.RatString()
	if new(big.Int).Mod(new(big.Int).Set(big.NewInt(1_000_000)), result.USD.Denom()).Sign() == 0 {
		amount = result.USD.FloatString(6)
	}
	if expected == nil {
		_, err = fmt.Fprintf(output, "aicost-usage-check usd=%s logs=%d\n", amount, result.LogCount)
	} else {
		delta := new(big.Rat).Sub(expected, result.USD)
		_, err = fmt.Fprintf(output, "aicost-usage-check usd=%s logs=%d expected_usd=%s delta_usd=%s match=%t\n",
			amount, result.LogCount, expected.RatString(), delta.RatString(), delta.Sign() == 0)
	}
	if err != nil {
		return errCheck
	}
	return nil
}
