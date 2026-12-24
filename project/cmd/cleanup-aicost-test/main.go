// cleanup-aicost-test is a standalone, local test-database maintenance command.
package main

import (
	"context"
	"flag"
	"fmt"
	"os"
	"time"

	"ai-drama-studio-server/internal/aicostcleanup"
)

func main() {
	var r aicostcleanup.Request
	flag.StringVar(&r.SocketDir, "socket-dir", "", "absolute Unix socket directory of the dedicated local PostgreSQL cluster")
	flag.StringVar(&r.Database, "database", "", "marked aicost_cleanup_test_* database")
	flag.StringVar(&r.Role, "role", "", "local PostgreSQL role with ownership of the test tables")
	port := flag.Uint("port", 5432, "port number in the PostgreSQL Unix socket filename")
	flag.Func("channel", "explicit AICost scope (repeat for each; only aicost-exit:* is a wildcard)", func(s string) error { r.Channels = append(r.Channels, s); return nil })
	flag.BoolVar(&r.Apply, "apply", false, "commit instead of exercising the transaction and rolling it back")
	flag.Usage = func() {
		fmt.Fprintln(os.Stderr, "Run only with the test API and workers stopped, on an isolated local copy of test data.")
		flag.PrintDefaults()
		fmt.Fprintf(os.Stderr, "Database comment must be exactly %q.\n", aicostcleanup.DatabaseMarker)
	}
	flag.Parse()
	if flag.NArg() != 0 || *port == 0 || *port > 65535 {
		flag.Usage()
		os.Exit(2)
	}
	r.Port = uint16(*port)
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()
	report, err := aicostcleanup.Run(ctx, r)
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
	mode := "dry-run (rolled back)"
	if report.Applied {
		mode = "applied"
	}
	fmt.Printf("%s: offerings=%d jobs=%d ledger_rows=%d quotes=%d wallets_touched=%d key_balances_touched=%d\n", mode,
		report.Offerings, report.Jobs, report.LedgerRows, report.Quotes, report.Wallets, report.Keys)
}
