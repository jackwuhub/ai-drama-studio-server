// Package aicostcleanup purges selected AICost offerings from an explicitly
// marked isolated test database. It does not use the application's DB config.
package aicostcleanup

import (
	"context"
	"errors"
	"fmt"
	"net"
	"net/url"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"time"
	"unicode"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
)

const DatabaseMarker = "isolated test database: AICost cleanup allowed"

var (
	ErrNotTestDatabase = errors.New("cleanup requires a dedicated local Unix socket and a marked aicost_cleanup_test_* database")
	ErrScope           = errors.New("cleanup requires explicit proven AICost channels; ambiguous or other-provider rows were found")
	ErrWalletInvariant = errors.New("wallet or API-key accounting cannot be reconciled; no cleanup applied")
	ErrConcurrent      = errors.New("another database client is connected; stop all application and worker processes before cleanup")
	testDatabaseName   = regexp.MustCompile(`^aicost_cleanup_test_[a-z0-9_]{1,40}$`)
	roleName           = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_]{0,62}$`)
)

type Request struct {
	SocketDir, Database, Role string
	Port                      uint16
	Channels                  []string
	Apply                     bool
}

type Report struct {
	Offerings, Jobs, LedgerRows, Quotes, Wallets, Keys int64
	Applied                                            bool
}

func (r Request) validate() error {
	if !testDatabaseName.MatchString(r.Database) || !roleName.MatchString(r.Role) || r.Port == 0 ||
		!filepath.IsAbs(r.SocketDir) || filepath.Clean(r.SocketDir) != r.SocketDir ||
		r.SocketDir == "/" || strings.ContainsAny(r.SocketDir, ",\x00\r\n") {
		return ErrNotTestDatabase
	}
	if len(r.Channels) == 0 || len(r.Channels) > 100 {
		return ErrScope
	}
	seen := map[string]bool{}
	for _, s := range r.Channels {
		if seen[s] || s != strings.TrimSpace(s) || len(s) > 120 || strings.IndexFunc(s, unicode.IsControl) >= 0 ||
			strings.EqualFold(s, "channel:xiaoxiao") {
			return ErrScope
		}
		if s != "primary-token" && s != "aicost-exit:*" && (strings.ContainsAny(s, "*?") ||
			!(strings.HasPrefix(s, "channel:") && len(s) > len("channel:") ||
				strings.HasPrefix(s, "aicost-exit:") && strings.Count(s, ":") >= 2 && !strings.HasSuffix(s, ":"))) {
			return ErrScope
		}
		seen[s] = true
	}
	return nil
}

// Run plans and exercises the same SQL in either mode; without Apply all
// changes and trigger alterations are rolled back. Errors are deliberately
// redacted at this boundary. Connection parameters are never printed or saved.
func Run(ctx context.Context, r Request) (Report, error) {
	if err := r.validate(); err != nil {
		return Report{}, err
	}
	params := url.Values{"host": {r.SocketDir}, "port": {strconv.Itoa(int(r.Port))}, "sslmode": {"disable"}, "user": {r.Role}, "dbname": {r.Database}}
	cfg, err := pgx.ParseConfig("postgresql:///?" + params.Encode())
	if err != nil {
		return Report{}, ErrNotTestDatabase
	}
	cfg.Fallbacks = nil
	cfg.ConnectTimeout = 5 * time.Second
	cfg.RuntimeParams = map[string]string{"application_name": "cleanup-aicost-test", "search_path": "pg_catalog,pg_temp"}
	wantSocket := filepath.Join(r.SocketDir, ".s.PGSQL."+strconv.Itoa(int(r.Port)))
	cfg.DialFunc = func(ctx context.Context, network, addr string) (net.Conn, error) {
		if network != "unix" || addr != wantSocket {
			return nil, ErrNotTestDatabase
		}
		return (&net.Dialer{}).DialContext(ctx, network, addr)
	}
	conn, err := pgx.ConnectConfig(ctx, cfg)
	if err != nil {
		return Report{}, errors.New("cleanup connection failed (details withheld)")
	}
	defer conn.Close(context.Background())
	return run(ctx, conn, r)
}

func run(ctx context.Context, conn *pgx.Conn, r Request) (Report, error) {
	tx, err := conn.BeginTx(ctx, pgx.TxOptions{AccessMode: pgx.ReadWrite})
	if err != nil {
		return Report{}, stageError("begin", err)
	}
	defer tx.Rollback(context.Background())
	if err := checkIsolation(ctx, tx, r); err != nil {
		return Report{}, err
	}
	report, err := purge(ctx, tx, r.Channels)
	if err != nil {
		return Report{}, err
	}
	if !r.Apply {
		if err = tx.Rollback(ctx); err != nil {
			return Report{}, stageError("roll back dry run", err)
		}
		return report, nil
	}
	if err = tx.Commit(ctx); err != nil {
		return Report{}, stageError("commit (outcome may be unknown; recheck before retrying)", err)
	}
	report.Applied = true
	return report, nil
}

func stageError(stage string, err error) error {
	var pg *pgconn.PgError
	if errors.As(err, &pg) {
		return fmt.Errorf("cleanup %s failed (SQLSTATE %s)", stage, pg.Code)
	}
	return fmt.Errorf("cleanup %s failed (details withheld)", stage)
}
