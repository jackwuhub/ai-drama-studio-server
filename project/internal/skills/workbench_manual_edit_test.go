package skills

import (
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/jackc/pgx/v5/pgconn"
)

func TestWorkbenchManualEditAllowedKeysAndRevision(t *testing.T) {
	ctx := context.Background()
	db := &fakeManualDB{resultRows: [][]any{{"library/story/wuxia/narrative", "# Old", "builtin", int64(4)}}, tag: pgconn.NewCommandTag("INSERT 0 1")}
	s := ManualStore{DB: db}
	items, err := s.WorkbenchManuals(ctx, "story.wuxia")
	if err != nil || len(items) != 1 || !items[0].Editable || items[0].Version != "builtin:4" || items[0].Shared {
		t.Fatalf("unexpected details: %+v %v", items, err)
	}
	edit := WorkbenchManualEdit{ManualKey: items[0].ManualKey, Version: items[0].Version, Markdown: "# New"}
	if err := s.SaveWorkbenchManual(ctx, "operator", "story.fantasy", edit); !errors.Is(err, ErrInvalidManual) {
		t.Fatalf("cross-option body edit: %v", err)
	}
	if err := s.SaveWorkbenchManual(ctx, "operator", "story.wuxia", edit); err != nil || !strings.Contains(db.queries[1], "'override'") || db.args[1][3] != int64(4) {
		t.Fatalf("missing guarded override: %v", err)
	}
	db.tag = pgconn.NewCommandTag("INSERT 0 0")
	if err := s.SaveWorkbenchManual(ctx, "operator", "story.wuxia", edit); !errors.Is(err, ErrRevisionConflict) {
		t.Fatalf("stale save was not rejected: %v", err)
	}
}

func TestWorkbenchUploadedManualEditUpdatesOnlyBodyAndRevision(t *testing.T) {
	db := &fakeManualDB{rows: []fakeManualRow{{values: []any{"# Uploaded", int64(7), "story", []string{"outline", "script"}}}}, tag: pgconn.NewCommandTag("INSERT 0 1")}
	s := ManualStore{DB: db}
	id := uploadedSkillID(testUploadUUID)
	items, err := s.WorkbenchManuals(context.Background(), id)
	if err != nil || len(items) != 1 || items[0].Version != "uploaded:7" || !items[0].Editable || !items[0].Shared {
		t.Fatalf("unexpected details: %+v %v", items, err)
	}
	if err := s.SaveWorkbenchManual(context.Background(), "operator", id, WorkbenchManualEdit{ManualKey: items[0].ManualKey, Version: items[0].Version, Markdown: "# New"}); err != nil {
		t.Fatal(err)
	}
	if query := db.queries[1]; !strings.Contains(query, "markdown_revision=$3") || strings.Contains(query, "label=") || strings.Contains(query, "stages=") {
		t.Fatalf("unexpected save query: %s", query)
	}
}
