package main

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"time"

	"ai-drama-studio-server/internal/config"
	"ai-drama-studio-server/internal/database"
	"ai-drama-studio-server/internal/models"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"
)

const advisoryLockID int64 = 726183640215001

type migration struct {
	version int64
	name    string
	path    string
	sql     string
	sha256  string
}

func main() {
	logger := slog.New(slog.NewJSONHandler(os.Stdout, nil))
	cfg, err := config.Load(os.Getenv)
	if err != nil {
		logger.Error("migration configuration invalid", "error", err)
		os.Exit(1)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()
	pool, err := database.Open(ctx, cfg)
	if err != nil {
		logger.Error("migration database connection failed", "error", err)
		os.Exit(1)
	}
	defer pool.Close()
	if err := migrate(ctx, pool, "migrations"); err != nil {
		logger.Error("database migration failed", "error", err)
		os.Exit(1)
	}
	logger.Info("database migrations completed")
}

func migrate(ctx context.Context, pool *pgxpool.Pool, directory string) error {
	migrations, err := loadMigrations(directory)
	if err != nil {
		return err
	}
	conn, err := pool.Acquire(ctx)
	if err != nil {
		return fmt.Errorf("acquire migration connection: %w", err)
	}
	defer conn.Release()
	if _, err := conn.Exec(ctx, "SELECT pg_advisory_lock($1)", advisoryLockID); err != nil {
		return fmt.Errorf("acquire migration lock: %w", err)
	}
	defer conn.Exec(context.Background(), "SELECT pg_advisory_unlock($1)", advisoryLockID) //nolint:errcheck

	for _, item := range migrations {
		var stored string
		err := conn.QueryRow(ctx, "SELECT checksum FROM public.schema_migrations WHERE version=$1", item.version).Scan(&stored)
		if err == nil {
			if stored != item.sha256 {
				return fmt.Errorf("migration %d checksum differs from database", item.version)
			}
			continue
		}
		var pgErr *pgconn.PgError
		migrationTableMissing := errors.As(err, &pgErr) && pgErr.Code == "42P01"
		if !errors.Is(err, pgx.ErrNoRows) && !migrationTableMissing {
			return fmt.Errorf("read migration version %d: %w", item.version, err)
		}
		tx, err := conn.Begin(ctx)
		if err != nil {
			return err
		}
		// Migration files contain multiple statements; make the protocol
		// explicit rather than relying on pgx's zero-argument Exec fallback.
		if _, err := tx.Exec(ctx, item.sql, pgx.QueryExecModeSimpleProtocol); err != nil {
			tx.Rollback(ctx) //nolint:errcheck
			return fmt.Errorf("execute migration %d: %w", item.version, err)
		}
		if item.version == 124 {
			if err := models.ProjectSavedPlatformConfigurations(ctx, tx); err != nil {
				tx.Rollback(ctx) //nolint:errcheck
				return fmt.Errorf("project saved platform model settings: %w", err)
			}
		}
		if item.version == 132 {
			updated, pending, err := models.AdoptPublishedXiaoxiaoReferences(ctx, tx)
			if err != nil {
				tx.Rollback(ctx) //nolint:errcheck
				return fmt.Errorf("adopt published Xiaoxiao references: %w", err)
			}
			fmt.Printf("published Xiaoxiao references: adopted=%d review=%d\n", updated, pending)
		}
		if item.version == 138 {
			updated, err := models.AdoptXiaoxiaoConfiguredPrices(ctx, tx)
			if err != nil {
				tx.Rollback(ctx) //nolint:errcheck
				return fmt.Errorf("adopt configured Xiaoxiao prices: %w", err)
			}
			fmt.Printf("platform configured Xiaoxiao prices: updated=%d\n", updated)
		}

		if item.version == 140 {
			updated, err := models.SeparatePlatformModelConfiguration(ctx, tx)
			if err != nil {
				tx.Rollback(ctx) //nolint:errcheck
				return fmt.Errorf("separate platform model configuration: %w", err)
			}
			fmt.Printf("platform model configurations separated: updated=%d\n", updated)
		}
		if item.version == 141 {
			updated, err := models.RemoveSavedPlatformImageParameters(ctx, tx)
			if err != nil {
				tx.Rollback(ctx) //nolint:errcheck
				return fmt.Errorf("remove legacy platform image parameters: %w", err)
			}
			fmt.Printf("platform image configurations updated: %d\n", updated)
		}
		if _, err := tx.Exec(ctx, `INSERT INTO public.schema_migrations(version,name,checksum)
			VALUES($1,$2,$3)
			ON CONFLICT(version) DO UPDATE SET name=EXCLUDED.name, checksum=EXCLUDED.checksum`, item.version, item.name, item.sha256); err != nil {
			tx.Rollback(ctx) //nolint:errcheck
			return fmt.Errorf("record checksum for migration %d: %w", item.version, err)
		}
		if err := tx.Commit(ctx); err != nil {
			return fmt.Errorf("commit migration %d: %w", item.version, err)
		}
	}
	return nil
}

func loadMigrations(directory string) ([]migration, error) {
	paths, err := filepath.Glob(filepath.Join(directory, "*.sql"))
	if err != nil {
		return nil, err
	}
	items := make([]migration, 0, len(paths))
	for _, path := range paths {
		base := filepath.Base(path)
		parts := strings.SplitN(strings.TrimSuffix(base, ".sql"), "_", 2)
		if len(parts) != 2 {
			return nil, fmt.Errorf("invalid migration filename %q", base)
		}
		version, err := strconv.ParseInt(parts[0], 10, 64)
		if err != nil {
			return nil, fmt.Errorf("invalid migration version %q", base)
		}
		data, err := os.ReadFile(path)
		if err != nil {
			return nil, err
		}
		canonical := canonicalMigration(data)
		sum := sha256.Sum256(canonical)
		items = append(items, migration{version: version, name: parts[1], path: path, sql: string(data), sha256: hex.EncodeToString(sum[:])})
	}
	sort.Slice(items, func(i, j int) bool { return items[i].version < items[j].version })
	for i := 1; i < len(items); i++ {
		if items[i].version == items[i-1].version {
			return nil, fmt.Errorf("duplicate migration version %d", items[i].version)
		}
	}
	return items, nil
}

func canonicalMigration(data []byte) []byte {
	text := string(data)
	marker := "VALUES (1, 'initial_schema', '"
	if start := strings.Index(text, marker); start >= 0 {
		checksumStart := start + len(marker)
		checksumEnd := checksumStart + 64
		if checksumEnd <= len(text) {
			text = text[:checksumStart] + strings.Repeat("0", 64) + text[checksumEnd:]
		}
	}
	return []byte(text)
}
