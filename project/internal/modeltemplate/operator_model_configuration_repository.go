package modeltemplate

import (
	"context"
	"encoding/json"
	"errors"
	"time"

	"ai-drama-studio-server/internal/models"
	"ai-drama-studio-server/internal/pricing"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"
)

type UpdateOperatorModelInput struct {
	ExpectedRevision        int64         `json:"expected_revision"`
	ExpectedConfigToken     string        `json:"expected_config_token,omitempty"`
	ExpectedCatalogSequence int64         `json:"expected_catalog_sequence,omitempty"`
	ExpectedStatus          string        `json:"expected_status"`
	LegacyPriceVersionID    string        `json:"legacy_price_version_id,omitempty"`
	Template                Template      `json:"template"`
	MarkupPercent           *string       `json:"markup_percent,omitempty"`
	PriceMode               string        `json:"price_mode,omitempty"`
	PricingRule             *pricing.Rule `json:"pricing_rule,omitempty"`
	PublicDescription       *string       `json:"public_description,omitempty"`
}

// OperatorModelConfigurationView is safe for the operator client. No raw
// upstream pricing source, private request contract, or credential is exposed.
type OperatorModelConfigurationView struct {
	PublicModelID         string                       `json:"public_model_id"`
	OfferingID            string                       `json:"offering_id"`
	UpstreamModelID       string                       `json:"upstream_model_id"`
	ChannelScope          string                       `json:"channel_scope"`
	ModelType             string                       `json:"model_type"`
	Status                string                       `json:"status"`
	RequestProtocol       string                       `json:"request_protocol,omitempty"`
	RequestProtocols      []string                     `json:"request_protocols"`
	TextFeatures          []models.APICapability       `json:"text_features,omitempty"`
	Revision              int64                        `json:"revision"`
	ConfigToken           string                       `json:"config_token,omitempty"`
	Template              Template                     `json:"template"`
	PublicDescription     string                       `json:"public_description"`
	BillingUnit           string                       `json:"billing_unit,omitempty"`
	ReferenceRule         *pricing.Rule                `json:"reference_rule,omitempty"`
	PricingRule           *pricing.Rule                `json:"pricing_rule,omitempty"`
	PublicationReady      bool                         `json:"publication_ready"`
	PricePreview          *models.OperatorPricePreview `json:"price_preview,omitempty"`
	XiaoxiaoPricePolicy   *models.XiaoxiaoPricePolicy  `json:"xiaoxiao_price_policy,omitempty"`
	LegacyPriceConversion bool                         `json:"legacy_price_conversion,omitempty"`
	MarkupPercent         string                       `json:"markup_percent,omitempty"`
	SupportsMarkupEdit    bool                         `json:"supports_markup_edit"`
	LegacyPriceVersionID  string                       `json:"legacy_price_version_id,omitempty"`
	UpdatedAt             *time.Time                   `json:"updated_at,omitempty"`
}

type operatorModelIdentity struct {
	offeringID, modelID, upstreamID, status, modelType, description, scope, capability string
}

func readOperatorModelIdentity(ctx context.Context, db modelTypeReader, modelID string, lock bool) (operatorModelIdentity, error) {
	var id operatorModelIdentity
	lookup := `id=public.offering_id_for_legacy_model_key($1)`
	var uuid pgtype.UUID
	if uuid.Scan(modelID) == nil && uuid.Valid {
		lookup = `id=$1`
	}
	query := `SELECT id::text,public.offering_legacy_model_key(id),upstream_model_id,status,CASE capability WHEN 'text' THEN 'text' WHEN 'video_generation' THEN 'video'
		WHEN 'image_generation' THEN 'image' WHEN 'image_edit' THEN 'image' ELSE 'other' END,
		COALESCE(operator_public_description,''),COALESCE(channel_scope,''),capability FROM public.model_offerings WHERE ` + lookup + ` AND status<>'retired'`
	if lock {
		query += ` FOR UPDATE`
	}
	err := db.QueryRow(ctx, query, modelID).Scan(&id.offeringID, &id.modelID, &id.upstreamID, &id.status, &id.modelType, &id.description, &id.scope, &id.capability)
	if errors.Is(err, pgx.ErrNoRows) {
		return id, ErrNotFound
	}
	return id, err
}

func validAICostPriceEdit(mode string, rule *pricing.Rule, markup *string) bool {
	return mode == "" && rule == nil && markup == nil || mode == models.AICostPlatformManualPrice && rule != nil && markup != nil
}

func requireOperatorModelScope(ctx context.Context, tx pgx.Tx, id operatorModelIdentity, scope string, xiaoxiaoOnly bool) error {
	if scope != "" && scope != id.scope || scope == "" && (id.scope == models.AICostCatalogScope || xiaoxiaoOnly && id.scope != models.XiaoxiaoCatalogScope) {
		return ErrNotFound
	}
	if scope == models.AICostCatalogScope {
		owned, err := models.IsOperatorManagedAICostOffering(ctx, tx, id.offeringID)
		if err != nil {
			return err
		}
		if !owned {
			return ErrNotFound
		}
	}
	return nil
}

func operatorModelView(ctx context.Context, tx pgx.Tx, id operatorModelIdentity, c models.CurrentConfiguration, legacyPriceID string) (OperatorModelConfigurationView, error) {
	v := OperatorModelConfigurationView{PublicModelID: id.modelID, OfferingID: id.offeringID, UpstreamModelID: id.upstreamID, ChannelScope: id.scope,
		ModelType: id.modelType, Status: id.status, Revision: c.Revision, ConfigToken: c.Token, PublicDescription: id.description,
		Template:    Template{SchemaVersion: SchemaVersion, ModelID: id.offeringID, Capabilities: []Capability{}},
		BillingUnit: c.BillingUnit, LegacyPriceVersionID: legacyPriceID, PublicationReady: c.HasPublicationContract()}
	if len(c.Specification) > 0 {
		if err := json.Unmarshal(c.Specification, &v.Template); err != nil || v.Template.ModelID != id.modelID && v.Template.ModelID != id.offeringID {
			return OperatorModelConfigurationView{}, ErrStorage
		}
		v.Template.ModelID = id.offeringID
		v.Template = editableLegacyDraft(v.Template)
		if v.Template.Capabilities == nil {
			v.Template.Capabilities = []Capability{}
		}
	}
	v.ReferenceRule = models.PlatformReferencePrice(c.UpstreamReference)
	v.RequestProtocol, v.RequestProtocols = requestProtocolsForView(v.Template, c.Specification)
	if id.capability == "text" && c.HasPublicationContract() {
		v.TextFeatures = models.PublishedTextFeatures(id.upstreamID, c.ExecutionConstraints)
	}
	if v.RequestProtocols == nil {
		v.RequestProtocols = []string{}
	}
	if len(c.PricingRule) > 0 {
		v.LegacyPriceConversion = models.HasLegacyAICostConversion(c)
		// A price-only draft is not serving traffic. Present its normalized
		// editable price; adoption persists a new version on save.
		if legacyPriceID != "" && v.LegacyPriceConversion {
			if normalized, changed, err := models.NormalizeCurrentAICostPrice(c); err == nil && changed {
				c = normalized
				v.LegacyPriceConversion = false
			}
		}
		v.PricingRule = new(pricing.Rule)
		if err := json.Unmarshal(c.PricingRule, v.PricingRule); err != nil || string(v.PricingRule.Unit) != c.BillingUnit {
			return OperatorModelConfigurationView{}, ErrStorage
		}
		v.MarkupPercent, v.SupportsMarkupEdit = models.CurrentPriceMarkup(c)
		if c.Revision == 0 && legacyPriceID == "" {
			v.SupportsMarkupEdit = false // Review-only published fallback cannot be edited.
		}
		if v.SupportsMarkupEdit {
			v.PricePreview = models.CurrentOperatorPricePreview(c)
		}
	}
	if !c.SavedAt.IsZero() {
		v.UpdatedAt = &c.SavedAt
	}
	if markup, ok := models.PlatformPriceMarkup(c.UpstreamReference); ok {
		v.MarkupPercent, v.SupportsMarkupEdit = markup, true

	}
	return v, nil
}

// ReadOperatorModel reads the offering and its editable configuration in one
// snapshot. A legacy price-only row is never adopted by visiting its editor.
func (s *Service) ReadOperatorModel(ctx context.Context, publicModelID string) (OperatorModelConfigurationView, error) {
	return s.ReadOperatorModelForScope(ctx, publicModelID, "")
}

func (s *Service) ReadOperatorModelForScope(ctx context.Context, publicModelID, scope string) (OperatorModelConfigurationView, error) {
	if err := validateModelID(publicModelID); err != nil {
		return OperatorModelConfigurationView{}, err
	}
	if s == nil || s.pool == nil {
		return OperatorModelConfigurationView{}, ErrStorage
	}
	var view OperatorModelConfigurationView
	err := pgx.BeginTxFunc(ctx, s.pool, pgx.TxOptions{IsoLevel: pgx.RepeatableRead, AccessMode: pgx.ReadOnly}, func(tx pgx.Tx) error {
		available, err := models.CurrentConfigurationAvailable(ctx, tx)
		if err != nil || !available {
			return ErrStorage
		}
		id, err := readOperatorModelIdentity(ctx, tx, publicModelID, false)
		if err != nil {
			return err
		}
		if err := requireOperatorModelScope(ctx, tx, id, scope, s.xiaoxiaoOnly); err != nil {
			return err
		}
		c, err := models.ReadCurrentConfiguration(ctx, tx, id.offeringID)
		if (s.xiaoxiaoOnly || scope == models.AICostCatalogScope) && errors.Is(err, pgx.ErrNoRows) {
			return ErrNotFound
		}
		var legacyPriceID string
		if errors.Is(err, pgx.ErrNoRows) {
			if id.status == "published" {
				// This price remains informational. Only the review fallback
				// serving it can attest which historical price is active.
				err = tx.QueryRow(ctx, `SELECT p.billing_unit,p.pricing_rule,p.upstream_reference,p.verified_channel_scope
					FROM public.model_publication_reviews r JOIN public.price_versions p ON p.id=r.price_version_id AND p.offering_id=r.offering_id
					WHERE r.offering_id=$1 AND r.decision='approved' AND r.reviewed_at<=statement_timestamp()
					AND p.effective_at<=statement_timestamp() AND (p.retired_at IS NULL OR p.retired_at>statement_timestamp())
					ORDER BY r.reviewed_at DESC,r.id DESC LIMIT 1`, id.offeringID).Scan(&c.BillingUnit, &c.PricingRule, &c.UpstreamReference, &c.VerifiedChannelScope)
			} else {
				legacyPriceID, c, err = models.ReadLegacyPriceForAdoption(ctx, tx, id.offeringID)
			}
		}
		if err != nil && !errors.Is(err, pgx.ErrNoRows) {
			return err
		}
		view, err = operatorModelView(ctx, tx, id, c, legacyPriceID)
		return err
	})
	return view, err
}

// UpdateOperatorModel persists a complete operator edit and changes a single
// current revision. A zero revision requires an explicit legacy price token
// for importing that exact unconfigured draft into the new storage.
func (s *Service) UpdateOperatorModel(ctx context.Context, operator, publicModelID string, input UpdateOperatorModelInput) (OperatorModelConfigurationView, error) {
	return s.UpdateOperatorModelForScope(ctx, operator, publicModelID, "", input)
}

func (s *Service) UpdateOperatorModelForScope(ctx context.Context, operator, publicModelID, scope string, input UpdateOperatorModelInput) (OperatorModelConfigurationView, error) {
	if s == nil || s.pool == nil {
		return OperatorModelConfigurationView{}, ErrStorage
	}
	priceMode := models.XiaoxiaoPriceFollow
	if scope == models.AICostCatalogScope {
		priceMode = models.AICostPlatformManualPrice
		if !input.Template.PlatformOwned || input.ExpectedRevision == 0 || input.ExpectedConfigToken == "" ||
			!validAICostPriceEdit(input.PriceMode, input.PricingRule, input.MarkupPercent) {
			return OperatorModelConfigurationView{}, ErrInvalid
		}
	}
	if input.ExpectedRevision < 0 || input.MarkupPercent != nil && input.PricingRule != nil && input.PriceMode != priceMode ||
		input.ExpectedCatalogSequence < 0 || input.ExpectedCatalogSequence != 0 && input.MarkupPercent == nil ||
		(input.ExpectedRevision == 0) != (input.LegacyPriceVersionID != "") ||
		(input.ExpectedStatus != "draft" && input.ExpectedStatus != "unpublished" && input.ExpectedStatus != "published") {
		return OperatorModelConfigurationView{}, ErrInvalid
	}
	var offeringKey pgtype.UUID
	if offeringKey.Scan(publicModelID) == nil && offeringKey.Valid && input.ExpectedRevision > 0 {
		var token pgtype.UUID
		if token.Scan(input.ExpectedConfigToken) != nil || !token.Valid {
			return OperatorModelConfigurationView{}, ErrInvalid
		}
	}
	if err := ValidateOperatorFields(input.Template); err != nil {
		return OperatorModelConfigurationView{}, err
	}
	raw, err := json.Marshal(input.Template)
	if err != nil || len(raw) > 128<<10 {
		return OperatorModelConfigurationView{}, ErrInvalid
	}
	var description *string
	if input.PublicDescription != nil {
		value, ok := models.NormalizeOperatorPublicDescription(*input.PublicDescription)
		if !ok {
			return OperatorModelConfigurationView{}, ErrInvalid
		}
		description = &value
	}
	var view OperatorModelConfigurationView
	err = pgx.BeginTxFunc(ctx, s.pool, pgx.TxOptions{IsoLevel: pgx.ReadCommitted}, func(tx pgx.Tx) error {
		available, err := models.CurrentConfigurationAvailable(ctx, tx)
		if err != nil || !available {
			return ErrStorage
		}
		target, err := readOperatorModelIdentity(ctx, tx, publicModelID, false)
		if err != nil {
			return err
		}
		if err := requireOperatorModelScope(ctx, tx, target, scope, s.xiaoxiaoOnly); err != nil {
			return err
		}
		priceEdit := input.MarkupPercent != nil || input.PricingRule != nil || input.PriceMode != ""
		if input.ExpectedCatalogSequence != 0 || input.PricingRule == nil && (input.MarkupPercent != nil || input.PriceMode != "") {
			return ErrInvalid
		}
		// Keep the same lock key as any remaining legacy writer until cutover.
		if _, err := tx.Exec(ctx, `SELECT public.lock_model_execution_configuration($1)`, target.modelID); err != nil {
			return err
		}
		var activeOperator string
		if err := tx.QueryRow(ctx, `SELECT id::text FROM public.operators WHERE id::text=$1 AND status='active' FOR SHARE`, operator).Scan(&activeOperator); err != nil {
			if errors.Is(err, pgx.ErrNoRows) {
				return models.ErrCatalogForbidden
			}
			return err
		}
		id, err := readOperatorModelIdentity(ctx, tx, publicModelID, true)
		if err != nil {
			return err
		}
		if id.status != input.ExpectedStatus || id.offeringID != target.offeringID || id.scope != target.scope {
			return ErrConflict
		}
		// Older editor clients can still echo their legacy template marker;
		// the current editor must use the already locked offering record.
		if input.Template.ModelID != id.offeringID && input.Template.ModelID != id.modelID {
			return ErrInvalid
		}
		current, err := models.ReadCurrentConfiguration(ctx, tx, id.offeringID)
		if input.ExpectedRevision == 0 {
			if !errors.Is(err, pgx.ErrNoRows) {
				if err != nil {
					return err
				}
				return ErrConflict
			}
			var legacyPriceID string
			legacyPriceID, current, err = models.ReadLegacyPriceForAdoption(ctx, tx, id.offeringID)
			if err == nil && legacyPriceID != input.LegacyPriceVersionID {
				return ErrConflict
			}
		}
		if errors.Is(err, pgx.ErrNoRows) || err == nil && (current.Revision != input.ExpectedRevision ||
			(input.ExpectedConfigToken != "" || priceEdit && current.Revision > 0) && current.Token != input.ExpectedConfigToken) {
			return ErrConflict
		}
		if err != nil {
			return err
		}
		var stored Template
		if len(current.Specification) > 0 && json.Unmarshal(current.Specification, &stored) != nil {
			return ErrStorage
		}
		// Permit old, never-published price-only drafts to initialize the
		// capability they already own, but not to change their formal category.
		if input.ExpectedRevision == 0 && id.status != "published" {
			for protocol := range templateProtocols(input.Template) {
				if operatorCapabilityCategory(models.OperatorRequestCapability(protocol)) != id.modelType {
					return invalid("request_protocol", "请从添加模型重新配置请求接口")
				}
			}
		} else if id.modelType == "text" {
			if err := validateSelectedRequestProtocol(input.Template, firstTextProtocol(input.Template, storedOperatorRequestProtocol(current.Specification))); err != nil {
				return err
			}
		} else if err := protectOperatorRequestProtocols(editableLegacyDraft(stored), input.Template); err != nil {
			return err
		}
		protocol := storedOperatorRequestProtocol(current.Specification)
		if id.modelType == "text" {
			protocol = firstTextProtocol(input.Template, protocol)
		}
		raw, err = marshalOperatorTemplate(input.Template, protocol)
		if err != nil || len(raw) > 128<<10 {
			return ErrInvalid
		}
		next := current
		next.Specification, err = models.BindCurrentConfigurationOffering(raw, id.offeringID)
		if err != nil {
			return err
		}
		if input.PricingRule != nil {
			if input.MarkupPercent == nil || input.ExpectedCatalogSequence != 0 || input.PriceMode != priceMode {
				return ErrInvalid
			}
			var snapshot string
			if err = tx.QueryRow(ctx, `SELECT upstream_snapshot_id::text FROM public.model_offerings WHERE id=$1`, id.offeringID).Scan(&snapshot); err != nil {
				return err
			}
			next, err = models.PlatformReferencePriceTerms(next, *input.PricingRule, *input.MarkupPercent, snapshot, id.upstreamID, id.scope)
		}
		if err != nil {
			return err
		}
		executable := len(input.Template.Capabilities) > 0
		next, err = models.PrepareEditableConfiguration(ctx, tx, current, next, executable)
		if err != nil {
			return err
		}
		saved, err := models.WriteCurrentConfiguration(ctx, tx, operator, input.ExpectedRevision, next)
		if errors.Is(err, models.ErrCurrentConfigurationConflict) {
			return ErrConflict
		}
		if err != nil {
			return err
		}
		if description != nil {
			id.description = *description
			if _, err = tx.Exec(ctx, `UPDATE public.model_offerings SET operator_public_description=$2 WHERE id=$1`, id.offeringID, *description); err != nil {
				return err
			}
		}
		view, err = operatorModelView(ctx, tx, id, saved, "")
		return err
	})
	if err != nil {
		return OperatorModelConfigurationView{}, err
	}
	return view, nil
}
