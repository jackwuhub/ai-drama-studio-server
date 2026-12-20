package config

import (
	"net/url"
	"strings"
	"testing"

	"github.com/jackc/pgx/v5/pgxpool"
)

func TestLoad(t *testing.T) {
	tests := []struct {
		name        string
		values      map[string]string
		wantAddr    string
		wantErrText string
	}{
		{"defaults", map[string]string{"DATABASE_URL": "postgres://user:pass@localhost:5432/app"}, "127.0.0.1:8080", ""},
		{"configured", map[string]string{"HTTP_ADDR": "127.0.0.1:9000", "DATABASE_URL": "postgres://user:pass@localhost:5432/app", "DB_MAX_CONNS": "10", "DB_MIN_CONNS": "2", "DB_TLS_MODE": "verify-full"}, "127.0.0.1:9000", ""},
		{"ipv6", map[string]string{"HTTP_ADDR": "[::1]:9000", "DATABASE_URL": "postgres://user:pass@localhost:5432/app"}, "[::1]:9000", ""},
		{"no port", map[string]string{"HTTP_ADDR": "localhost", "DATABASE_URL": "postgres://user:pass@localhost:5432/app"}, "", "HTTP_ADDR"},
		{"zero port", map[string]string{"HTTP_ADDR": "127.0.0.1:0", "DATABASE_URL": "postgres://user:pass@localhost:5432/app"}, "", "HTTP_ADDR"},
		{"large port", map[string]string{"HTTP_ADDR": "127.0.0.1:65536", "DATABASE_URL": "postgres://user:pass@localhost:5432/app"}, "", "HTTP_ADDR"},
		{"database required", map[string]string{}, "", "DATABASE_URL"},
		{"database scheme", map[string]string{"DATABASE_URL": "mysql://user:pass@localhost/app"}, "", "DATABASE_URL"},
		{"database password", map[string]string{"DATABASE_URL": "postgres://user@localhost/app"}, "", "password"},
		{"database name", map[string]string{"DATABASE_URL": "postgres://user:pass@localhost"}, "", "database name"},
		{"invalid pool", map[string]string{"DATABASE_URL": "postgres://user:pass@localhost/app", "DB_MAX_CONNS": "0"}, "", "DB_MAX_CONNS"},
		{"min exceeds max", map[string]string{"DATABASE_URL": "postgres://user:pass@localhost/app", "DB_MAX_CONNS": "2", "DB_MIN_CONNS": "3"}, "", "DB_MIN_CONNS"},
		{"private network production", map[string]string{"DATABASE_URL": "postgres://user:pass@localhost/app", "DB_TLS_MODE": "disable", "APP_ENV": "production"}, "127.0.0.1:8080", ""},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			cfg, err := Load(func(key string) string {
				return tc.values[key]
			})
			if cfg.HTTPAddr != tc.wantAddr {
				t.Errorf("HTTPAddr = %q, want %q", cfg.HTTPAddr, tc.wantAddr)
			}
			if tc.wantErrText == "" && err != nil {
				t.Fatalf("Load() error = %v", err)
			}
			if tc.wantErrText != "" {
				if err == nil || !strings.Contains(err.Error(), tc.wantErrText) {
					t.Fatalf("Load() error = %v, want substring %q", err, tc.wantErrText)
				}
			}
		})
	}
}

func TestAiCostRMBIgnoresLegacyFXSettings(t *testing.T) {
	cfg, err := Load(func(key string) string {
		return map[string]string{"DATABASE_URL": "postgres://user:pass@localhost/app", "AICOST_POINTS_PER_USD": "7.3", "AICOST_CNY_PER_USD": "7.2", "AICOST_QUOTA_PER_USD": "250000"}[key]
	})
	if err != nil || cfg.AICostCNYPerUSD != "1" || cfg.AICostPointsPerUSD != "1" || cfg.AICostQuotaPerUSD != 250000 {
		t.Fatalf("new prices must use RMB 1:1 without changing the quota divisor: %+v, %v", cfg, err)
	}
}

func TestSplitDatabaseSettings(t *testing.T) {
	env := map[string]string{"DB_HOST": "::1", "DB_PORT": "5433", "DB_NAME": "app / dev", "DB_USER": "uid@dev", "DB_PASSWORD": " a@:/?#%=+ '$ ", "DB_TLS_MODE": "disable"}
	load := func() (Config, error) { return Load(func(key string) string { return env[key] }) }
	cfg, err := load()
	if err != nil {
		t.Fatal(err)
	}
	conn, err := pgxpool.ParseConfig(cfg.DatabaseURL)
	if err != nil || conn.ConnConfig.Host != "::1" || conn.ConnConfig.Port != 5433 || conn.ConnConfig.Database != env["DB_NAME"] ||
		conn.ConnConfig.User != env["DB_USER"] || conn.ConnConfig.Password != env["DB_PASSWORD"] || conn.ConnConfig.TLSConfig != nil {
		t.Fatal("split credentials did not round-trip through pgx")
	}
	delete(env, "DB_PORT")
	if cfg, err = load(); err != nil {
		t.Fatal(err)
	}
	u, _ := url.Parse(cfg.DatabaseURL)
	if u.Port() != "5432" {
		t.Fatal("wrong default port")
	}
	for _, key := range []string{"DB_HOST", "DB_NAME", "DB_USER", "DB_PASSWORD"} {
		value := env[key]
		delete(env, key)
		if _, err := load(); err == nil || !strings.Contains(err.Error(), key) || (env["DB_PASSWORD"] != "" && strings.Contains(err.Error(), env["DB_PASSWORD"])) {
			t.Fatalf("missing %s should report only the field", key)
		}
		env[key] = value
	}
	env["DB_HOST"] = "db?host=unexpected"
	if _, err := load(); err == nil {
		t.Fatal("accepted an invalid host")
	}
	env["DATABASE_URL"] = "postgres://user:pass@localhost/app"
	if cfg, err = load(); err != nil || cfg.DatabaseURL != env["DATABASE_URL"] {
		t.Fatal("legacy connection URL override no longer works")
	}
}
