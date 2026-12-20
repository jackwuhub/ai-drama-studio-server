package modeltemplate

import (
	"context"
	"testing"

	"ai-drama-studio-server/internal/models"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
)

type importDefaultFixture struct {
	readErr error
	raw     []byte
	writes  int
}

type importDefaultRow struct{ f *importDefaultFixture }

func (r importDefaultRow) Scan(dest ...any) error {
	if r.f.readErr == nil {
		*dest[0].(*[]byte) = r.f.raw
	}
	return r.f.readErr
}

func (f *importDefaultFixture) QueryRow(context.Context, string, ...any) pgx.Row {
	return importDefaultRow{f}
}

func (f *importDefaultFixture) Exec(_ context.Context, _ string, args ...any) (pgconn.CommandTag, error) {
	f.writes++
	f.raw = args[3].([]byte)
	return pgconn.NewCommandTag("INSERT 0 1"), nil
}

func TestImportDefaultsAreOptionalAndNotCreatedForMissingModels(t *testing.T) {
	const snapshot = "00000000-0000-4000-8000-000000000001"
	payload := []byte(`{"success":true,"data":{"catalog_version":"v1","models":[{"model_name":"m","model_type":"language","supported_endpoint_types":["openai"]}]}}`)
	f := &importDefaultFixture{readErr: pgx.ErrNoRows}
	want, err := importDefault(t.Context(), f, snapshot, "m", payload)
	if err != nil || f.writes != 1 || want.ParserVersion != models.RequestAssociationVersion || want.ModelType != "text" {
		t.Fatalf("first import: %+v, writes=%d, err=%v", want, f.writes, err)
	}
	f.readErr = nil
	cached, err := importDefault(t.Context(), f, snapshot, "m", nil)
	if err != nil || f.writes != 1 || cached.SnapshotID != want.SnapshotID {
		t.Fatalf("cache lookup: %+v, writes=%d, err=%v", cached, f.writes, err)
	}
	f.readErr = pgx.ErrNoRows
	missing, err := importDefault(t.Context(), f, snapshot, "absent", payload)
	if err != nil || !missing.modelMissing || f.writes != 1 {
		t.Fatalf("missing model should not be recorded: %+v err=%v", missing, err)
	}
	f.readErr = &pgconn.PgError{Code: "42P01"}
	fallback, err := importDefault(t.Context(), f, snapshot, "m", payload)
	if err != nil || fallback.ModelType != want.ModelType || f.writes != 1 {
		t.Fatalf("prefill without table: %+v err=%v", fallback, err)
	}
}
