package models

import (
	"context"
	"errors"
	"reflect"
	"strings"
	"testing"

	"github.com/jackc/pgx/v5"
)

type xiaoxiaoOfferingLockTx struct {
	pgx.Tx
	t   *testing.T
	row pgx.Row
}

func (tx xiaoxiaoOfferingLockTx) QueryRow(_ context.Context, query string, args ...any) pgx.Row {
	tx.t.Helper()
	if !strings.Contains(query, "COALESCE(to_jsonb(o)->>'channel_scope',r.source_scope,'')=$2 FOR UPDATE OF o") ||
		!reflect.DeepEqual(args, []any{"offering", XiaoxiaoCatalogScope}) {
		tx.t.Fatalf("missing scoped offering lock: %q %v", query, args)
	}
	return tx.row
}

func TestXiaoxiaoOfferingLockRejectsOutOfScopeIDAsNotFound(t *testing.T) {
	for _, tc := range []struct {
		name string
		row  pgx.Row
		want error
	}{
		{"active scope", reviewTestRow{values: []any{"offering"}}, nil},
		{"missing or retired provider", reviewTestRow{err: pgx.ErrNoRows}, ErrCatalogNotFound},
	} {
		t.Run(tc.name, func(t *testing.T) {
			err := lockXiaoxiaoOffering(t.Context(), xiaoxiaoOfferingLockTx{t: t, row: tc.row}, "offering")
			if got := xiaoxiaoCatalogOperationError(err); !errors.Is(got, tc.want) {
				t.Fatalf("got %v, want %v", got, tc.want)
			}
		})
	}
}
