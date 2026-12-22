package models

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
)

// PreparedOperatorModelCreation is a validated first-save candidate. The
// selected upstream source is evidence, not a platform model or saved price.
type PreparedOperatorModelCreation struct {
	operator, scope, snapshot string
	price                     PriceDraft
	manualAt                  time.Time
}

func (p PreparedOperatorModelCreation) PublicModelID() string   { return p.price.PublicModelID }
func (p PreparedOperatorModelCreation) UpstreamModelID() string { return p.price.Source.ModelID }
func (p PreparedOperatorModelCreation) ModelType() string {
	switch p.price.Capability {
	case "text":
		return "text"
	case "image_generation", "image_edit":
		return "image"
	case "video_generation":
		return "video"
	default:
		return "other"
	}
}

// PrepareOperatorModelCreation performs all upstream network access and price
// resolution before a database transaction is opened. Exactly one source is
// required; the handler supplies the credential scope of the selected channel.
func (s CatalogStore) PrepareOperatorModelCreation(ctx context.Context, operator, scope string, catalog *PriceDraftInput, manual *ManualAICostModel) (PreparedOperatorModelCreation, error) {
	var prepared PreparedOperatorModelCreation
	if (catalog == nil) == (manual == nil) || !validCatalogUUID(operator) ||
		(scope != AICostPrimaryScope && (!strings.HasPrefix(scope, "channel:") || len(scope) == len("channel:"))) {
		return prepared, ErrCatalogInput
	}
	if s.verifyVisibility == nil {
		return prepared, ErrCatalogStorage
	}
	var input PriceDraftInput
	var manualData *aicostCatalogData
	if manual != nil {
		declaration, err := s.prepareManualAICostModel(ctx, operator, scope, *manual)
		if err != nil {
			return prepared, err
		}
		input, manualData, prepared.manualAt = declaration.input, &declaration.data, declaration.fetchedAt
		s.verifyVisibility = nil // The manual preparation already verified visibility.
	} else {
		input = *catalog
		if input.ExpectedVersion != 0 || input.ApplyToPublished || input.ReusePriceSource ||
			(input.AICostBilling != nil && input.AICostBilling.PointsPerUSD != AICostPointsPerYuan) ||
			(scope != AICostPrimaryScope && VideoUpscaleResolution(input.ModelID) != "") {
			return prepared, ErrCatalogInput
		}
	}
	publicID := ChannelModelID(scope, input.ModelID)
	price, err := s.resolveOperatorPriceDraft(ctx, operator, publicID, scope, input, manualData, func(input PriceDraftInput, source PriceSource) (PriceDraft, error) {
		return PriceDraft{PublicModelID: publicID, DisplayName: input.DisplayName, Capability: input.Capability, Rule: input.Rule, Source: source}, nil
	})
	if err != nil {
		return PreparedOperatorModelCreation{}, err
	}
	prepared.operator, prepared.scope, prepared.snapshot, prepared.price = operator, scope, input.SnapshotID, price
	return prepared, nil
}

// WriteInitialConfiguration creates the sole current configuration, reusing
// the model identity when a removed offering is re-added. A competing save of
// an active offering conflicts rather than overwriting its configuration.
func (p PreparedOperatorModelCreation) WriteInitialConfiguration(ctx context.Context, tx pgx.Tx, specification []byte, publicDescription string, executable bool) (CurrentConfiguration, error) {
	var empty CurrentConfiguration
	if tx == nil || !validCatalogUUID(p.operator) || p.price.PublicModelID == "" || !json.Valid(specification) {
		return empty, ErrCatalogInput
	}
	if description, valid := NormalizeOperatorPublicDescription(publicDescription); !valid || description != publicDescription {
		return empty, ErrCatalogInput
	}
	available, err := CurrentConfigurationAvailable(ctx, tx)
	if err != nil || !available {
		return empty, ErrCatalogStorage
	}
	source := p.price.Source
	// Serialize saves of an exact upstream model across channels (including
	// claims on retired names), without locking another upstream model's saves.
	if _, err := tx.Exec(ctx, `SELECT pg_advisory_xact_lock(hashtextextended('operator-model-save:' || $1, 0))`, source.ModelID); err != nil {
		return empty, err
	}
	var operator string
	if err := tx.QueryRow(ctx, `SELECT id::text FROM public.operators WHERE id=$1 AND status='active' FOR SHARE`, p.operator).Scan(&operator); err != nil {
		if err == pgx.ErrNoRows {
			return empty, ErrCatalogForbidden
		}
		return empty, err
	}
	groupLock := source.ModelID
	if strings.HasPrefix(p.scope, "channel:") {
		groupLock = p.scope + "/" + source.ModelID
	}
	if _, err := tx.Exec(ctx, `SELECT pg_advisory_xact_lock(hashtextextended('aicost-price-group:' || $1, 0))`, groupLock); err != nil {
		return empty, err
	}
	var exists bool
	if err := tx.QueryRow(ctx, `SELECT EXISTS(SELECT 1 FROM public.model_offerings o
		WHERE o.channel_scope=$1 AND o.upstream_model_id=$2 AND o.status<>'retired')`,
		p.scope, source.ModelID).Scan(&exists); err != nil {
		return empty, err
	}
	if exists {
		return empty, ErrPriceDraftConflict
	}
	var archivedID string
	// Legacy duplicates remain independent. Restore the most recently removed
	// row, with deterministic tie-breaks, without moving any history or ACL.
	err = tx.QueryRow(ctx, `SELECT o.id::text FROM public.model_offerings o
		WHERE o.channel_scope=$1 AND o.upstream_model_id=$2 AND o.status='retired'
		ORDER BY o.updated_at DESC,o.created_at DESC,o.id LIMIT 1`, p.scope, source.ModelID).Scan(&archivedID)
	if err != nil && !errors.Is(err, pgx.ErrNoRows) {
		return empty, err
	}
	if !MatchesAICostExitScope(p.scope, p.price.Capability, source.Group) {
		return empty, ErrPriceGroupConflict
	}
	if source.PriceMultiplier == "" {
		var fixedGroup string
		err := tx.QueryRow(ctx, fixedAICostGroupQuery, source.ModelID, p.scope).Scan(&fixedGroup)
		if err != nil && err != pgx.ErrNoRows {
			return empty, err
		}
		if fixedGroup != "" && source.Group != fixedGroup {
			return empty, ErrPriceGroupConflict
		}
	}
	if p.manualAt.IsZero() {
		if _, err := tx.Exec(ctx, `SELECT pg_advisory_xact_lock(hashtextextended('aicost-catalog:' || $1, 0))`, p.scope); err != nil {
			return empty, err
		}
		var latest string
		err := tx.QueryRow(ctx, `SELECT id::text FROM public.upstream_catalog_snapshots
			WHERE source_scope=$1 AND fetch_status='succeeded' AND catalog_version IS DISTINCT FROM $2 ORDER BY fetched_at DESC,id DESC LIMIT 1`, p.scope, manualCatalogVersion).Scan(&latest)
		if err != nil && err != pgx.ErrNoRows {
			return empty, err
		}
		if !strings.EqualFold(latest, p.snapshot) {
			return empty, ErrCatalogSnapshotStale
		}
	} else {
		source.SnapshotID, err = insertManualSourceTx(ctx, tx, source.SnapshotID, p.scope, source.Specification, p.manualAt)
		if err != nil {
			return empty, err
		}
	}
	id := archivedID
	var inserted pgconn.CommandTag
	if id != "" {
		inserted, err = tx.Exec(ctx, `UPDATE public.model_offerings SET upstream_snapshot_id=$2,display_name=$3,capability=$4,
			operator_public_description=$5,status='unpublished',listed_at=NULL,updated_by=$6,updated_at=clock_timestamp()
			WHERE id=$1 AND status='retired'`, id, source.SnapshotID, p.price.DisplayName, p.price.Capability, publicDescription, p.operator)
	} else {
		id, err = catalogUUID()
		if err != nil {
			return empty, err
		}
		// Formal offerings have only their UUID, with no historical key.
		inserted, err = tx.Exec(ctx, `INSERT INTO public.model_offerings
			(id,upstream_snapshot_id,upstream_model_id,display_name,capability,created_by,updated_by,channel_scope,operator_public_description,status)
			VALUES ($1,$2,$3,$4,$5,$6,$6,$7,$8,'unpublished') ON CONFLICT DO NOTHING`,
			id, source.SnapshotID, source.ModelID, p.price.DisplayName, p.price.Capability, p.operator, p.scope, publicDescription)
	}
	if err != nil {
		return empty, err
	}
	if inserted.RowsAffected() != 1 {
		return empty, ErrPriceDraftConflict
	}
	specification, err = BindCurrentConfigurationOffering(specification, id)
	if err != nil {
		return empty, err
	}
	rule, err := json.Marshal(p.price.Rule)
	if err != nil {
		return empty, err
	}
	reference, err := json.Marshal(source)
	if err != nil {
		return empty, err
	}
	next, err := PrepareEditableConfiguration(ctx, tx, empty, CurrentConfiguration{
		OfferingID: id, Specification: specification, BillingUnit: string(p.price.Rule.Unit), PricingRule: rule, UpstreamReference: reference,
	}, executable)
	if err != nil {
		return empty, err
	}
	return WriteCurrentConfiguration(ctx, tx, p.operator, 0, next)
}

// BindCurrentConfigurationOffering stores the same UUID as the row FK,
// not an independently mutable model identity supplied by a consumer.
func BindCurrentConfigurationOffering(raw []byte, offeringID string) ([]byte, error) {
	var template map[string]json.RawMessage
	if !validCatalogUUID(offeringID) || json.Unmarshal(raw, &template) != nil || template == nil {
		return nil, ErrCatalogInput
	}
	template["model_id"], _ = json.Marshal(offeringID)
	return json.Marshal(template)
}
