package modeltemplate

import (
	"context"
	"encoding/json"
	"errors"

	"ai-drama-studio-server/internal/models"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
)

type importDefaultsStore interface {
	QueryRow(context.Context, string, ...any) pgx.Row
	Exec(context.Context, string, ...any) (pgconn.CommandTag, error)
}

// ImportDefault is the opt-in lookup for operator prefill. Call only after
// authorizing access to the selected upstream snapshot. Saved configuration
// and execution must never call this method.
func (s *Service) ImportDefault(ctx context.Context, snapshotID, model string, payload []byte) (CatalogSuggestion, error) {
	if s == nil || s.pool == nil {
		return SuggestFromCatalog(snapshotID, model, payload)
	}
	return importDefault(ctx, s.pool, snapshotID, model, payload)
}

func importDefault(ctx context.Context, db importDefaultsStore, snapshotID, model string, payload []byte) (CatalogSuggestion, error) {
	if err := validateModelID(model); err != nil {
		return CatalogSuggestion{}, err
	}
	var raw []byte
	err := db.QueryRow(ctx, `SELECT suggestion FROM public.model_import_defaults
		WHERE snapshot_id=$1 AND upstream_model_id=$2 AND parser_version=$3`, snapshotID, model, models.RequestAssociationVersion).Scan(&raw)
	if err == nil {
		var result CatalogSuggestion
		if json.Unmarshal(raw, &result) != nil || result.SnapshotID != snapshotID || result.ParserVersion != models.RequestAssociationVersion ||
			Validate(Template{SchemaVersion: SchemaVersion, ModelID: model, Capabilities: result.Capabilities}) != nil {
			return CatalogSuggestion{}, ErrStorage
		}
		return result, nil
	}
	var pgErr *pgconn.PgError
	if errors.As(err, &pgErr) && pgErr.Code == "42P01" {
		// Existing installs or deliberate removal of the optional cache still
		// support prefill from the source until the endpoint itself is removed.
		return SuggestFromCatalog(snapshotID, model, payload)
	}
	if !errors.Is(err, pgx.ErrNoRows) {
		return CatalogSuggestion{}, ErrStorage
	}
	result, err := SuggestFromCatalog(snapshotID, model, payload)
	if err != nil || result.modelMissing {
		return result, err
	}
	raw, err = json.Marshal(result)
	if err != nil {
		return CatalogSuggestion{}, ErrStorage
	}
	_, err = db.Exec(ctx, `INSERT INTO public.model_import_defaults (snapshot_id,upstream_model_id,parser_version,suggestion)
		VALUES ($1,$2,$3,$4::jsonb) ON CONFLICT DO NOTHING`, snapshotID, model, models.RequestAssociationVersion, raw)
	if err != nil && !(errors.As(err, &pgErr) && pgErr.Code == "42P01") {
		return CatalogSuggestion{}, ErrStorage
	}
	return result, nil
}
