// Package testdb refuses destructive integration tests unless they target an
// explicitly named disposable database on a loopback PostgreSQL server.
package testdb

import (
	"context"
	"errors"
	"net"
	"net/url"
	"strings"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
)

var ErrUnsafe = errors.New("integration test requires a disposable local database")

// Validate checks the URL without ever including credentials in errors.
// Operators must create a dedicated local database whose name starts with
// ai_drama_test_; a production/RDS database is never an acceptable test target.
func Validate(raw string) error {
	u, err := url.Parse(raw)
	if err != nil || u == nil || (u.Scheme != "postgres" && u.Scheme != "postgresql") || u.User == nil {
		return ErrUnsafe
	}
	if u.Hostname() != "localhost" && net.ParseIP(u.Hostname()) == nil {
		return ErrUnsafe
	}
	ip := net.ParseIP(u.Hostname())
	if ip != nil && !ip.IsLoopback() {
		return ErrUnsafe
	}
	name := strings.TrimPrefix(u.Path, "/")
	if !strings.HasPrefix(name, "ai_drama_test_") || len(name) < len("ai_drama_test_")+3 || strings.Contains(name, "/") {
		return ErrUnsafe
	}
	if u.RawQuery != "" {
		q := u.Query()
		if q.Get("host") != "" || q.Get("service") != "" || q.Get("hostaddr") != "" {
			return ErrUnsafe
		}
	}
	if u.Query().Get("application_name") != "ai_drama_disposable_test" {
		return ErrUnsafe
	}
	return nil
}

// VerifyConnected checks the server's own database identity after connecting.
// URL syntax alone cannot protect against a local TCP forward to a remote RDS.
// Each integration test must use this before its first CREATE/INSERT/DELETE.
func VerifyConnected(ctx context.Context, pool *pgxpool.Pool) error {
	if pool == nil {
		return ErrUnsafe
	}
	check, cancel := context.WithTimeout(ctx, 3*time.Second)
	defer cancel()
	var db, app, server string
	var port int
	err := pool.QueryRow(check, `SELECT current_database(), current_setting('application_name', true), host(inet_server_addr()), inet_server_port()`).Scan(&db, &app, &server, &port)
	if err != nil || !strings.HasPrefix(db, "ai_drama_test_") || app != "ai_drama_disposable_test" || port < 1 || port > 65535 {
		return ErrUnsafe
	}
	ip := net.ParseIP(server)
	if ip == nil || !ip.IsLoopback() {
		return ErrUnsafe
	}
	return nil
}
