package skills

import (
	"context"
	"errors"
	"os"
	"reflect"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
)

func TestWailsReplacementRejectsIncompleteSources(t *testing.T) {
	for _, manuals := range []map[string]string{
		nil,
		{projectContract: "contract", "vprompt/kling": "video"},
		{projectContract: "contract", "library/era/tang.md": "era", "vprompt/kling.md": "noncanonical"},
		{projectContract: "contract", "library/era/tang.md": "era", "vprompt/kling": "video", "h3/old.md": "obsolete"},
	} {
		if _, _, err := wailsReplacementArrays(manuals); !errors.Is(err, ErrInvalidManual) {
			t.Fatalf("expected incomplete or invalid source to fail, got %v", err)
		}
	}
}

func TestWailsReplacementPostgres(t *testing.T) {
	dsn := os.Getenv("SKILL_REPLACEMENT_TEST_DATABASE_URL")
	if dsn == "" {
		t.Skip("SKILL_REPLACEMENT_TEST_DATABASE_URL not set")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	conn, err := pgx.Connect(ctx, dsn)
	if err != nil {
		t.Fatal("test database unavailable")
	}
	defer conn.Close(context.Background())
	tx, err := conn.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback(context.Background())
	if _, err := tx.Exec(ctx, `CREATE TEMP TABLE skill_manuals (
		path text, source text, body text, revision bigint DEFAULT 1, updated_at timestamptz DEFAULT now(), PRIMARY KEY(path, source));
		INSERT INTO skill_manuals(path, source, body, revision) VALUES
		('core/00_project_contract','builtin','old',3), ('h3/old.md','builtin','obsolete',1),
		('core/00_project_contract','override','operator',5), ('stage/outline','override','custom',1)`); err != nil {
		t.Fatal(err)
	}
	keys, bodies, err := wailsReplacementArrays(map[string]string{
		projectContract: "new", "library/era/tang.md": "era", "vprompt/kling": "video",
	})
	if err != nil {
		t.Fatal(err)
	}
	broken := errors.New("backup failed")
	if _, err := replaceWailsBuiltinsTx(ctx, tx, keys, bodies, func([]Manual) error { return broken }); !errors.Is(err, broken) {
		t.Fatalf("backup failure not propagated: %v", err)
	}
	result, err := replaceWailsBuiltinsTx(ctx, tx, keys, bodies, func(previous []Manual) error {
		want := []Manual{{Path: projectContract, Body: "old", Source: "builtin", Revision: 3}, {Path: "h3/old.md", Body: "obsolete", Source: "builtin", Revision: 1}}
		if !reflect.DeepEqual(previous, want) {
			t.Fatal("backup must contain unchanged old builtins and exclude overrides")
		}
		return nil
	})
	if err != nil || result != (WailsBuiltinReplacement{Added: 2, Updated: 1, Retired: 1, Overrides: 2, Shadowed: 1}) {
		t.Fatalf("unexpected result %+v: %v", result, err)
	}
	result, err = replaceWailsBuiltinsTx(ctx, tx, keys, bodies, func([]Manual) error { return nil })
	if err != nil || result != (WailsBuiltinReplacement{Overrides: 2, Shadowed: 1}) {
		t.Fatalf("second run not idempotent: %+v %v", result, err)
	}
	var builtinRevision, overrideRevision int64
	err = tx.QueryRow(ctx, `SELECT max(revision) FILTER (WHERE source = 'builtin'), max(revision) FILTER (WHERE source = 'override') FROM skill_manuals WHERE path = $1`, projectContract).Scan(&builtinRevision, &overrideRevision)
	if err != nil || builtinRevision != 4 || overrideRevision != 5 {
		t.Fatalf("unexpected revisions: %d %d %v", builtinRevision, overrideRevision, err)
	}
}
