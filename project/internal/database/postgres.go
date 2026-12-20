package database

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"fmt"
	"os"

	"ai-drama-studio-server/internal/config"
	"github.com/jackc/pgx/v5/pgxpool"
)

// Open creates and verifies the PostgreSQL connection pool. It never logs the URL.
func Open(ctx context.Context, cfg config.Config) (*pgxpool.Pool, error) {
	poolCfg, err := pgxpool.ParseConfig(cfg.DatabaseURL)
	if err != nil {
		return nil, fmt.Errorf("parse PostgreSQL configuration: invalid database settings")
	}
	poolCfg.MaxConns = cfg.DatabaseMaxConns
	poolCfg.MinConns = cfg.DatabaseMinConns
	poolCfg.ConnConfig.ConnectTimeout = cfg.DatabaseTimeout

	tlsConfig, err := newTLSConfig(poolCfg.ConnConfig.TLSConfig, cfg.DatabaseTLSMode, os.Getenv("DB_TLS_CA_FILE"))
	if err != nil {
		return nil, err
	}
	poolCfg.ConnConfig.TLSConfig = tlsConfig

	pool, err := pgxpool.NewWithConfig(ctx, poolCfg)
	if err != nil {
		return nil, fmt.Errorf("create PostgreSQL connection pool: invalid database configuration")
	}
	if err := pool.Ping(ctx); err != nil {
		pool.Close()
		return nil, fmt.Errorf("connect to PostgreSQL: %w", safeDatabaseError(err))
	}
	return pool, nil
}

func newTLSConfig(base *tls.Config, mode, caFile string) (*tls.Config, error) {
	if mode == "disable" {
		return nil, nil
	}
	tlsConfig := &tls.Config{MinVersion: tls.VersionTLS12}
	if base != nil {
		tlsConfig.ServerName = base.ServerName
	}
	if mode == "require" {
		tlsConfig.InsecureSkipVerify = true // #nosec G402 -- explicitly non-production mode; production rejects this setting.
		return tlsConfig, nil
	}
	if caFile != "" {
		pem, err := os.ReadFile(caFile)
		if err != nil {
			return nil, fmt.Errorf("read DB_TLS_CA_FILE: %w", err)
		}
		roots, err := x509.SystemCertPool()
		if err != nil || roots == nil {
			roots = x509.NewCertPool()
		}
		if !roots.AppendCertsFromPEM(pem) {
			return nil, fmt.Errorf("DB_TLS_CA_FILE contains no valid CA certificate")
		}
		tlsConfig.RootCAs = roots
	}
	return tlsConfig, nil
}

func safeDatabaseError(_ error) error {
	return fmt.Errorf("connection failed (PostgreSQL details withheld)")
}
