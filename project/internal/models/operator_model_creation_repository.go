package models

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"time"

	"ai-drama-studio-server/internal/pricing"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
)

// PreparedOperatorModelCreation is a validated first-save candidate. The
// selected upstream source is evidence, not a platform model or saved price.
type PreparedOperatorModelCreation struct {
	operator, scope, snapshot string
	price                     PriceDraft
	manualAt                  time.Time
	explicit                  bool
	store                     CatalogStore
	defaultMarkup             string
}

// OperatorRequestCapability maps an explicit protocol independently of directory labels and price evidence.
func OperatorRequestCapability(protocol string) string {
	switch protocol {
	case "openai_chat", "openai_responses", "anthropic_messages", "gemini_generate_content":
		return "text"
	case "openai_images", "gemini_image":
		return "image_generation"
	case "openai_image_edit", "gemini_image_edit":
		return "image_edit"
	case "openai_videos":
		return "video_generation"
	}
	return ""
}

func (s CatalogStore) PrepareExplicitOperatorModelCreation(ctx context.Context, operator, scope, model, snapshot, protocol string, readd bool) (PreparedOperatorModelCreation, error) {
	capability := OperatorRequestCapability(protocol)
	validModel := validIdentifier(model, 160) && validPublicText(model, 160, true)
	if scope == XiaoxiaoCatalogScope {
		// Catalog identity is exact, even when it contains spaces. The saved
		// offering's public call name is allocated separately by the database.
		validModel = validXiaoxiaoCatalogName(model) && validPublicText(model, 200, true)
	}
	if !s.Available() || !validCatalogUUID(operator) || !validModel ||
		capability == "" || snapshot != "" && !validCatalogUUID(snapshot) || scope != AICostPrimaryScope && (!strings.HasPrefix(scope, "channel:") || len(scope) == len("channel:")) {
		return PreparedOperatorModelCreation{}, ErrCatalogInput
	}
	if scope == AICostCatalogScope && snapshot != "" {
		return PreparedOperatorModelCreation{}, ErrCatalogInput
	}

	return PreparedOperatorModelCreation{operator: operator, scope: scope, snapshot: snapshot, explicit: true, store: s,
		price: PriceDraft{PublicModelID: ChannelModelID(scope, model), Capability: capability, DisplayName: model, Source: PriceSource{ModelID: model}},
	}, nil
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

// PrepareOperatorModelCreation resolves pricing without checking live upstream
// visibility before a database transaction is opened. Exactly one source is
// required; the handler supplies the credential scope of the selected channel.
func (s CatalogStore) PrepareOperatorModelCreation(ctx context.Context, operator, scope string, catalog *PriceDraftInput, manual *ManualAICostModel) (PreparedOperatorModelCreation, error) {
	var prepared PreparedOperatorModelCreation
	if scope == XiaoxiaoCatalogScope || (catalog == nil) == (manual == nil) || !validCatalogUUID(operator) ||
		(scope != AICostPrimaryScope && (!strings.HasPrefix(scope, "channel:") || len(scope) == len("channel:"))) {
		return prepared, ErrCatalogInput
	}
	s.verifyVisibility = nil
	var input PriceDraftInput
	var manualData *aicostCatalogData
	if manual != nil {
		declaration, err := s.prepareManualAICostModel(ctx, operator, scope, *manual, false)
		if err != nil {
			return prepared, err
		}
		input, manualData, prepared.manualAt = declaration.input, &declaration.data, declaration.fetchedAt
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
func (p PreparedOperatorModelCreation) WriteInitialConfiguration(ctx context.Context, tx pgx.Tx, specification []byte, publicDescription string, executable bool, edits ...OperatorModelReadd) (CurrentConfiguration, error) {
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
	if p.explicit && p.scope == XiaoxiaoCatalogScope {
		// Match follow's scope-first ordering before verifying or locking rows.
		if err := LockXiaoxiaoOperatorPricing(ctx, tx); err != nil {
			return empty, err
		}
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
	if p.explicit {
		if len(edits) != 1 {
			return empty, ErrCatalogInput
		}
		return p.writeExplicitConfiguration(ctx, tx, specification, publicDescription, edits[0])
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

// OperatorModelReadd binds an edit to the exact revision first read by the operator.
type OperatorModelReadd struct {
	ExpectedRevision        *int64
	ExpectedToken           string
	ExpectedCatalogSequence int64
	MarkupPercent           *string
	PriceMode               string
	PricingRule             *pricing.Rule
	KeepDescription         bool
	PrepareTemplate         func(CurrentConfiguration) ([]byte, error)
}

func (p PreparedOperatorModelCreation) writeExplicitConfiguration(ctx context.Context, tx pgx.Tx, specification []byte, description string, edit OperatorModelReadd) (CurrentConfiguration, error) {
	var current CurrentConfiguration
	var previous CurrentConfiguration
	var expectedSnapshot string
	priceMode := "follow"
	if p.scope == AICostCatalogScope {
		priceMode = AICostPlatformManualPrice
		if !platformOwnedSpecification(specification) || p.snapshot != "" {
			return current, ErrCatalogInput
		}
	}
	if edit.PriceMode != priceMode && edit.PriceMode != "" || edit.ExpectedCatalogSequence != 0 ||
		edit.PricingRule != nil && (edit.PriceMode != priceMode || edit.MarkupPercent == nil) ||
		edit.PricingRule == nil && edit.MarkupPercent != nil {
		return current, ErrCatalogInput
	}
	var id, status string
	err := tx.QueryRow(ctx, `SELECT id::text,status FROM public.model_offerings
		WHERE channel_scope=$1 AND upstream_model_id=$2
		ORDER BY (status='retired'),updated_at DESC,created_at DESC,id LIMIT 1`, p.scope, p.UpstreamModelID()).Scan(&id, &status)
	if err != nil && !errors.Is(err, pgx.ErrNoRows) {
		return current, err
	}
	if id != "" {
		// Use the same key as the current editor/legacy writers, before taking the offering lock.
		if _, err := tx.Exec(ctx, `SELECT public.lock_model_execution_configuration(public.offering_legacy_model_key($1::uuid))`, id); err != nil {
			return current, err
		}
		if err := tx.QueryRow(ctx, `SELECT status FROM public.model_offerings WHERE id=$1 FOR UPDATE`, id).Scan(&status); err != nil {
			return current, err
		}
		if p.scope == AICostCatalogScope {
			var owned bool
			if err := tx.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM public.model_offerings o
				JOIN public.model_source_receipts r ON r.id=o.upstream_snapshot_id
				WHERE o.id=$1 AND `+operatorAICostReceipt+`)`, id).Scan(&owned); err != nil {
				return current, err
			}
			if !owned {
				return current, ErrCurrentConfigurationConflict
			}
		}
		if status != "unpublished" && status != "draft" && status != "retired" {
			return current, ErrCurrentConfigurationConflict
		}
	}
	if id != "" && status != "retired" {
		var legacyPriceID string
		current, err = ReadCurrentConfiguration(ctx, tx, id)
		if p.scope == AICostCatalogScope && (errors.Is(err, pgx.ErrNoRows) || err == nil && !platformOwnedSpecification(current.Specification)) {
			return CurrentConfiguration{}, ErrCurrentConfigurationConflict
		}
		if errors.Is(err, pgx.ErrNoRows) {
			legacyPriceID, current, err = ReadLegacyPriceForAdoption(ctx, tx, id)
			if errors.Is(err, pgx.ErrNoRows) {
				// Do not overwrite a historical review/activation or untrusted retained price.
				var hasPrice bool
				if err := tx.QueryRow(ctx, `SELECT EXISTS(SELECT 1 FROM public.price_versions WHERE offering_id=$1)`, id).Scan(&hasPrice); err != nil {
					return CurrentConfiguration{}, err
				}
				if hasPrice {
					return CurrentConfiguration{}, ErrCurrentConfigurationConflict
				}
				current, err = CurrentConfiguration{OfferingID: id}, nil
			}
		}
		if err != nil {
			return CurrentConfiguration{}, err
		}
		token := current.Token
		if legacyPriceID != "" {
			token = legacyPriceID
		}
		if edit.ExpectedRevision == nil || *edit.ExpectedRevision != current.Revision || edit.ExpectedToken != token {
			return CurrentConfiguration{}, ErrCurrentConfigurationConflict
		}
		if edit.PrepareTemplate != nil {
			specification, err = edit.PrepareTemplate(current)
			if err != nil {
				return CurrentConfiguration{}, err
			}
		}
		previous = current
		if _, err = tx.Exec(ctx, `UPDATE public.model_offerings SET capability=$2,
			operator_public_description=CASE WHEN $3 THEN operator_public_description ELSE $4 END,
			updated_by=$5,updated_at=clock_timestamp() WHERE id=$1`, id, p.price.Capability, edit.KeepDescription, description, p.operator); err != nil {
			return CurrentConfiguration{}, err
		}
	} else {
		if edit.ExpectedRevision != nil || edit.ExpectedToken != "" {
			return CurrentConfiguration{}, ErrCurrentConfigurationConflict
		}
		if edit.PricingRule == nil {
			return CurrentConfiguration{}, ErrCatalogInput
		}
		snapshot, terms, err := platformModelPriceSource(ctx, tx, p.scope, p.UpstreamModelID(), *edit.PricingRule, *edit.MarkupPercent)
		if err != nil {
			return CurrentConfiguration{}, err
		}
		current = terms
		expectedSnapshot = snapshot
		if id == "" {
			id, err = catalogUUID()
			if err != nil {
				return CurrentConfiguration{}, err
			}
			inserted, err := tx.Exec(ctx, `INSERT INTO public.model_offerings
				(id,upstream_snapshot_id,upstream_model_id,display_name,capability,created_by,updated_by,channel_scope,operator_public_description,status)
				VALUES ($1,NULLIF($2,'')::uuid,$3,$4,$5,$6,$6,$7,$8,'unpublished') ON CONFLICT DO NOTHING`,
				id, snapshot, p.UpstreamModelID(), p.price.DisplayName, p.price.Capability, p.operator, p.scope, description)
			if err != nil {
				return CurrentConfiguration{}, err
			}
			if inserted.RowsAffected() != 1 {
				return CurrentConfiguration{}, ErrCurrentConfigurationConflict
			}
		} else if _, err := tx.Exec(ctx, `UPDATE public.model_offerings SET upstream_snapshot_id=NULLIF($2,'')::uuid,capability=$3,operator_public_description=$4,
			status='unpublished',listed_at=NULL,updated_by=$5,updated_at=clock_timestamp() WHERE id=$1 AND status='retired'`,
			id, snapshot, p.price.Capability, description, p.operator); err != nil {
			return CurrentConfiguration{}, err
		}
	}
	next := current
	next.OfferingID, next.Specification = id, specification
	if edit.PricingRule != nil {
		if expectedSnapshot == "" {
			if err := tx.QueryRow(ctx, `SELECT upstream_snapshot_id::text FROM public.model_offerings WHERE id=$1`, id).Scan(&expectedSnapshot); err != nil {
				return CurrentConfiguration{}, err
			}
		}
		next, err = PlatformReferencePriceTerms(next, *edit.PricingRule, *edit.MarkupPercent, expectedSnapshot, p.UpstreamModelID(), p.scope)
		if err != nil {
			return CurrentConfiguration{}, err
		}
	}
	next, err = PrepareEditableConfiguration(ctx, tx, previous, next, true)
	if err != nil {
		return CurrentConfiguration{}, err
	}
	return WriteCurrentConfiguration(ctx, tx, p.operator, previous.Revision, next)
}

func platformModelPriceSource(ctx context.Context, tx pgx.Tx, scope, model string, rule pricing.Rule, markup string) (string, CurrentConfiguration, error) {
	var receipt string
	err := tx.QueryRow(ctx, `SELECT id::text FROM public.model_source_receipts
		WHERE source_scope=$1 AND catalog_version='platform-owned-v1' AND fetch_status='succeeded'
		ORDER BY fetched_at,id LIMIT 1`, scope).Scan(&receipt)
	if errors.Is(err, pgx.ErrNoRows) {
		receipt, err = catalogUUID()
		if err == nil {
			_, err = tx.Exec(ctx, `INSERT INTO public.model_source_receipts(id,source_scope,catalog_version,fetch_status,fetched_at)
				VALUES($1,$2,'platform-owned-v1','succeeded',clock_timestamp())`, receipt, scope)
		}
	}
	if err != nil {
		return "", CurrentConfiguration{}, err
	}
	terms, err := PlatformReferencePriceTerms(CurrentConfiguration{}, rule, markup, receipt, model, scope)
	return receipt, terms, err
}

// A platform declaration identifies the route without asserting that it
// appears in a supplier directory. The receipt records its platform origin.
func xiaoxiaoPlatformPriceSource(ctx context.Context, tx pgx.Tx, modelID string, rule pricing.Rule) (string, CurrentConfiguration, error) {
	var terms CurrentConfiguration
	if validateListingRule(rule) != nil {
		return "", terms, ErrCatalogInput
	}
	var receipt string
	err := tx.QueryRow(ctx, `SELECT id::text FROM public.model_source_receipts
        WHERE source_scope=$1 AND catalog_version='platform-owned-v1' AND fetch_status='succeeded'
		ORDER BY fetched_at,id LIMIT 1`, XiaoxiaoCatalogScope).Scan(&receipt)
	if errors.Is(err, pgx.ErrNoRows) {
		receipt, err = catalogUUID()
		if err != nil {
			return "", terms, err
		}
		_, err = tx.Exec(ctx, `INSERT INTO public.model_source_receipts(id,source_scope,catalog_version,fetch_status,fetched_at)
			VALUES($1,$2,'platform-owned-v1','succeeded',clock_timestamp())`, receipt, XiaoxiaoCatalogScope)
	}
	if err != nil {
		return "", terms, err
	}
	spec, _ := json.Marshal(map[string]string{"model_name": modelID})
	source := PriceSource{Provider: xiaoxiaoPriceProvider, SnapshotID: receipt, CatalogVersion: "platform-owned-v1",
		ModelID: modelID, Specification: spec, BillingMode: BillingResponseUsage}
	terms.BillingUnit = string(rule.Unit)
	terms.PricingRule, _ = json.Marshal(rule)
	terms.UpstreamReference, _ = json.Marshal(source)
	return receipt, terms, nil
}

func bindXiaoxiaoPlatformPriceSource(ctx context.Context, tx pgx.Tx, operator, offeringID, modelID string, rule pricing.Rule) (CurrentConfiguration, error) {
	receipt, terms, err := xiaoxiaoPlatformPriceSource(ctx, tx, modelID, rule)
	if err != nil {
		return terms, err
	}
	tag, err := tx.Exec(ctx, `UPDATE public.model_offerings SET upstream_snapshot_id=$2,updated_by=$3,updated_at=clock_timestamp()
		WHERE id=$1 AND channel_scope=$4 AND upstream_model_id=$5`, offeringID, receipt, operator, XiaoxiaoCatalogScope, modelID)
	if err != nil {
		return terms, err
	}
	if tag.RowsAffected() != 1 {
		return terms, ErrCatalogInput
	}
	return terms, nil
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
