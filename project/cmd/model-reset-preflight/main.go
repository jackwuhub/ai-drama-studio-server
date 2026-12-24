// model-reset-preflight emits a counts-only and schema-only model reset report.
// There is intentionally no apply mode and no application configuration lookup.
package main

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"time"

	"ai-drama-studio-server/internal/modelresetpreflight"
	"github.com/jackc/pgx/v5"
)

func main() {
	if err := run(); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}

func run() error {
	database := flag.String("expect-database", "", "expected DB name; must match explicit DSN and connected database")
	role := flag.String("expect-role", "", "expected read-only role; must match explicit DSN and connected role")
	flag.Usage = func() {
		fmt.Fprintln(os.Stderr, "Usage: model-reset-preflight --expect-database DB --expect-role ROLE < protected-dsn-file")
		fmt.Fprintln(os.Stderr, "Reads exactly one explicit PostgreSQL URI from stdin; use a read-only role and TLS verify-full for TCP.")
		flag.PrintDefaults()
	}
	flag.Parse()
	if flag.NArg() != 0 || *database == "" || *role == "" {
		return errors.New("explicit --expect-database and --expect-role are required; see --help")
	}
	// pgx otherwise reads libpq variables; this standalone program must not
	// inherit an app host, fallback, password or session options.
	for _, pair := range os.Environ() {
		name, _, _ := strings.Cut(pair, "=")
		if strings.HasPrefix(name, "PG") {
			if err := os.Unsetenv(name); err != nil {
				return errors.New("could not clear inherited libpq configuration")
			}
		}
	}
	if fi, err := os.Stdin.Stat(); err != nil || fi.Mode()&os.ModeCharDevice != 0 {
		return errors.New("supply the database URI over redirected stdin, not the command line or terminal")
	}
	const maxDSN = 16384
	data, err := io.ReadAll(io.LimitReader(os.Stdin, maxDSN+1))
	if err != nil || len(data) > maxDSN {
		return errors.New("could not read bounded database URI from stdin")
	}
	cfg, err := config(strings.TrimSpace(string(data)), *database, *role)
	if err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()
	conn, err := pgx.ConnectConfig(ctx, cfg)
	if err != nil {
		return errors.New("preflight connection failed (details withheld)")
	}
	defer conn.Close(ctx)
	report, err := modelresetpreflight.Run(ctx, conn, *database, *role)
	if err != nil {
		return err
	}
	enc := json.NewEncoder(os.Stdout)
	enc.SetIndent("", "  ")
	return enc.Encode(report)
}

func config(dsn, database, role string) (*pgx.ConnConfig, error) {
	invalid := errors.New("invalid explicit DB URI or identity; TCP requires verify-full and an explicit port (details withheld)")
	u, err := url.Parse(dsn)
	if err != nil || u.Scheme != "postgresql" || u.User == nil || u.User.Username() != role || u.Path != "/"+database ||
		u.Fragment != "" || strings.ContainsAny(dsn, "\x00\r\n\t") {
		return nil, invalid
	}
	q, err := url.ParseQuery(u.RawQuery)
	if err != nil {
		return nil, invalid
	}
	for name, values := range q {
		if (name != "sslmode" && name != "sslrootcert" && name != "host" && name != "port") || len(values) != 1 || values[0] == "" {
			return nil, invalid
		}
	}
	wantHost := u.Hostname()
	if u.Host == "" {
		wantHost = q.Get("host")
		if !filepath.IsAbs(wantHost) || filepath.Clean(wantHost) != wantHost || strings.Contains(wantHost, ",") ||
			q.Get("port") == "" || q.Get("sslmode") != "disable" || q.Has("sslrootcert") {
			return nil, invalid
		}
	} else if wantHost == "" || strings.Contains(wantHost, ",") || u.Port() == "" || q.Has("host") || q.Has("port") || q.Get("sslmode") != "verify-full" {
		return nil, invalid
	}
	// Avoid automatic ~/.pgpass and service configuration reads, in addition to
	// clearing all environment defaults in run(). /dev/null contains no entries.
	q.Set("passfile", os.DevNull)
	u.RawQuery = q.Encode()
	cfg, err := pgx.ParseConfig(u.String())
	if err != nil || cfg.Database != database || cfg.User != role || cfg.Host != wantHost || len(cfg.Fallbacks) != 0 {
		return nil, invalid
	}
	cfg.RuntimeParams = map[string]string{"application_name": "model-reset-preflight", "default_transaction_read_only": "on", "search_path": "pg_catalog,pg_temp"}
	cfg.ConnectTimeout = 5 * time.Second
	return cfg, nil
}
