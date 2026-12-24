// Package modelresetpreflight reports the scope and blockers of an all-provider
// model and generation reset. It never runs the reset or modifies accounting.
package modelresetpreflight

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
)

type Report struct {
	Migration          int              `json:"migration"`
	ResetTableRows     map[string]int64 `json:"reset_table_rows"`
	PreservedTableRows map[string]int64 `json:"preserved_table_rows"`
	OfferingsByScope   map[string]int64 `json:"offerings_by_scope_class"`
	JobsByScope        map[string]int64 `json:"jobs_by_scope_class"`
	CallsByProvider    map[string]int64 `json:"calls_by_provider_class"`
	LedgerByType       map[string]int64 `json:"generation_ledger_by_type"`
	Blockers           map[string]int64 `json:"blocker_counts"`
	ForeignKeys        []ForeignKey     `json:"incoming_foreign_keys"`
	DeleteOrder        []string         `json:"direct_fk_delete_order"`
	DeleteGuards       []DeleteGuard    `json:"user_delete_triggers"`
}

type ForeignKey struct {
	Child      string `json:"child"`
	Parent     string `json:"parent"`
	Constraint string `json:"constraint"`
	OnDelete   string `json:"on_delete"`
	External   bool   `json:"outside_reset_inventory"`
}

type DeleteGuard struct {
	Table   string `json:"table"`
	Trigger string `json:"trigger"`
	Enabled string `json:"enabled"`
}

// Run opens exactly one repeatable, read-only snapshot. Identity or query
// failures return no partial report, and do not expose data or credentials.
func Run(ctx context.Context, conn *pgx.Conn, database, role string) (Report, error) {
	if database == "" || role == "" {
		return Report{}, errors.New("explicit database and role are required")
	}
	tx, err := conn.BeginTx(ctx, pgx.TxOptions{IsoLevel: pgx.RepeatableRead, AccessMode: pgx.ReadOnly})
	if err != nil {
		return Report{}, stageError("begin read-only transaction", err)
	}
	defer func() {
		rollbackCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		_ = tx.Rollback(rollbackCtx)
	}()
	report, err := inspect(ctx, tx, database, role)
	if err != nil {
		return Report{}, err
	}
	if err := tx.Rollback(ctx); err != nil {
		return Report{}, stageError("close read-only transaction", err)
	}
	return report, nil
}

func stageError(stage string, err error) error {
	var pg *pgconn.PgError
	if errors.As(err, &pg) {
		return fmt.Errorf("preflight %s failed (SQLSTATE %s)", stage, pg.Code)
	}
	return fmt.Errorf("preflight %s failed (details withheld)", stage)
}

// order puts referencing tables before referenced tables. External children
// appear in the report as review gates, never as implicit deletion targets.
func order(targets []string, edges []ForeignKey) ([]string, bool) {
	remaining := make(map[string]int, len(targets))
	parents := make(map[string][]string, len(targets))
	for _, t := range targets {
		remaining[t] = 0
	}
	for _, e := range edges {
		if !e.External {
			remaining[e.Parent]++
			parents[e.Child] = append(parents[e.Child], e.Parent)
		}
	}
	result := make([]string, 0, len(targets))
	for len(remaining) != 0 {
		ready := ""
		for t, n := range remaining {
			if n == 0 && (ready == "" || t < ready) {
				ready = t
			}
		}
		if ready == "" {
			return nil, false
		}
		result = append(result, ready)
		delete(remaining, ready)
		for _, parent := range parents[ready] {
			remaining[parent]--
		}
	}
	return result, true
}
