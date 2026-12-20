package modeltemplate

import (
	"context"
	"errors"
	"strings"
	"testing"

	"ai-drama-studio-server/internal/models"
	"github.com/jackc/pgx/v5"
)

type modelTypeQuery func(context.Context, string, ...any) pgx.Row

func (f modelTypeQuery) QueryRow(ctx context.Context, query string, args ...any) pgx.Row {
	return f(ctx, query, args...)
}

type modelTypeRow struct{ raw, fallback string }

func (r modelTypeRow) Scan(dest ...any) error {
	*dest[0].(*[]byte) = []byte(r.raw)
	*dest[1].(*string) = r.fallback
	return nil
}

func TestDraftModelTypePrefersPlatformIdentityAndFallsBackToCatalog(t *testing.T) {
	const model = "gemini-3-pro-image-preview"
	for _, tc := range []struct{ raw, fallback, want string }{
		{`{"model_name":"gemini-3-pro-image-preview","model_type":"language","supported_endpoint_types":["gemini"]}`, "text", "text"},
		{`{"model_name":"gemini-3-pro-image-preview","model_type":"language","supported_endpoint_types":["gemini"]}`, "", "image"},
		{`{"model_name":"conflicted","supported_endpoint_types":["openai-video","image-generation"]}`, "", "other"},
		{"", "video", "video"}, {"", "other", "other"}, {"", "", ""},
	} {
		db := modelTypeQuery(func(_ context.Context, sql string, args ...any) pgx.Row {
			if !strings.Contains(sql, "ORDER BY fetched_at DESC,id DESC LIMIT 1") || !strings.Contains(sql, "catalog_version IS DISTINCT FROM $3") || len(args) != 3 || args[0] != model || args[1] != models.AICostPrimaryScope || args[2] != models.ManualCatalogVersion {
				t.Fatalf("classification must use current primary catalog and exact model: %s %v", sql, args)
			}
			return modelTypeRow{tc.raw, tc.fallback}
		})
		got, err := currentModelType(t.Context(), db, model)
		if got != tc.want || err != nil {
			t.Errorf("got %q, %v; want %q", got, err, tc.want)
		}
	}
	if _, err := currentModelType(t.Context(), modelTypeQuery(func(context.Context, string, ...any) pgx.Row {
		return brokenModelTypeRow{}
	}), model); !errors.Is(err, ErrStorage) {
		t.Fatalf("classification failure did not block: %v", err)
	}
}

type brokenModelTypeRow struct{}

func (brokenModelTypeRow) Scan(...any) error { return errors.New("storage failure") }
