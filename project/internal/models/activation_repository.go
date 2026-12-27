package models

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strconv"
	"strings"
	"time"

	"ai-drama-studio-server/internal/pricing"
	"ai-drama-studio-server/internal/videoduration"
	"github.com/jackc/pgx/v5"
)

// Activation is the immutable server configuration selected when a model is
// published. It records no review, test, or upstream usage claim.
type Activation struct {
	CurrentConfiguration                                                bool
	ID, Capability, Endpoint, CredentialScope, UpstreamModel, MaxPoints string
	Constraints, Catalog, RuleJSON                                      []byte
	Price                                                               pricing.Version
	PriceSource                                                         PriceSource
}

const activationAvailabilityQuery = `SELECT to_regclass('public.model_activation_contracts') IS NOT NULL
	AND EXISTS (SELECT 1 FROM public.schema_migrations WHERE version=18)`

func activationAvailable(ctx context.Context, db quoteReader) (bool, error) {
	var available bool
	err := db.QueryRow(ctx, activationAvailabilityQuery).Scan(&available)
	return available, err
}

const currentActivationFrom = ` FROM public.model_offerings o
JOIN public.model_activation_contracts a ON a.id=public.current_model_activation_id(o.id,o.upstream_snapshot_id,o.upstream_model_id,o.published_at,$1)
JOIN public.price_versions p ON p.id=a.price_version_id
WHERE o.status='published' AND o.published_at<=$1 `

const activationPublicColumns = `SELECT o.id::text,public.offering_legacy_model_key(o.id),o.display_name,COALESCE(o.public_description,''),o.capability,
	a.public_parameters,p.billing_unit,a.public_price_rule,COALESCE(a.max_points::text,'')`
const activationPublicQuery = activationPublicColumns + currentActivationFrom

func publicCatalogQuery(ctx context.Context, db quoteReader) (string, error) {
	return publicCatalogQueryWithPrice(ctx, db, false)
}

const missingCurrentConfigurationSQL = ` AND NOT EXISTS (SELECT 1 FROM public.model_current_configurations cfg WHERE cfg.offering_id=o.id)`

// Only the public presentation read needs the pinned platform rule. Keep the
// authorization and operator query shapes unchanged.
func publicCatalogQueryWithPrice(ctx context.Context, db quoteReader, includePrice bool) (string, error) {
	return publicCatalogQueryFiltered(ctx, db, includePrice, "")
}

// filter is a repository-defined SQL predicate on the offering, never client
// input. Apply it to each branch before joining expensive eligibility evidence.
func publicCatalogQueryFiltered(ctx context.Context, db quoteReader, includePrice bool, filter string) (string, error) {
	available, err := activationAvailable(ctx, db)
	if err != nil {
		return "", err
	}
	activation, legacy := activationPublicQuery, publicModelColumns+publicModelEligibility
	if includePrice {
		const priceColumns = `, p.pricing_rule, o.published_at, `
		const legacyAlias = `, COALESCE(p.upstream_reference->>'provider'='aicost' AND public.offering_legacy_model_key(o.id)<>o.upstream_model_id AND public.offering_legacy_model_key(o.id)<>o.id::text AND public.offering_legacy_model_key(o.id) !~ '^mdl-[0-9a-f]{32}$',false)`
		const activationAlias = legacyAlias + ` AND COALESCE(a.credential_scope NOT LIKE 'channel:%',true)`
		const icon = `, COALESCE(p.upstream_reference->'upstream_spec'->>'icon',''),COALESCE(o.upstream_model_id,'')`
		const fallbackDescription = `COALESCE(NULLIF(o.public_description,''),left(p.upstream_reference->'upstream_spec'->>'description',1000),'')`
		// The estimate can only use the same immutable price row that authorized
		// the projection, and only when its pinned origin matches that contract.
		// Looking the provenance field up as JSON preserves the fallback on pre-47 schemas.
		tieredSource := func(contract string) string {
			return `, CASE WHEN o.capability='text' AND p.billing_unit='tiered'
				AND to_jsonb(p)->>'verified_channel_scope'=` + contract + `.credential_scope
				AND p.upstream_reference->>'snapshot_id'=` + contract + `.source_snapshot_id::text
				AND p.upstream_reference->>'model_id'=o.upstream_model_id
				THEN jsonb_build_object('scope',` + contract + `.credential_scope,'reference',p.upstream_reference) END`
		}
		const publicOverride = `, to_jsonb(o)->>'operator_public_description'`
		activation = strings.Replace(activationPublicColumns, `COALESCE(o.public_description,'')`, fallbackDescription, 1) + priceColumns + `a.constraints_json` + activationAlias + icon + tieredSource("a") + publicOverride + currentActivationFrom
		legacy = strings.Replace(publicModelColumns, `COALESCE(o.public_description,'')`, fallbackDescription, 1) + priceColumns + `r.reviewed_constraints` + legacyAlias + icon + tieredSource("r") + publicOverride + publicModelEligibility
	}
	// The new AICost channel is never authorized by a historical review or
	// activation, even when the current-configuration rollout is opted in.
	activation += ` AND a.credential_scope<>'` + AICostCatalogScope + `'` + filter
	legacy += ` AND r.credential_scope<>'` + AICostCatalogScope + `'` + filter
	if !available {
		return legacy + publicModelOrder, nil
	}
	current, err := currentConfigurationAvailable(ctx, db)
	if err != nil {
		return "", err
	}
	if current {
		return currentConfigurationPublicQuery(ctx, includePrice) + filter + ` UNION ALL ` + activation + missingCurrentConfigurationSQL + ` UNION ALL ` + legacy + missingCurrentConfigurationSQL + `
			AND NOT EXISTS (SELECT 1 FROM public.model_activation_contracts a WHERE a.offering_id=o.id AND a.activated_at<=o.published_at)`, nil
	}
	return activation + ` UNION ALL ` + legacy + `
		AND NOT EXISTS (SELECT 1 FROM public.model_activation_contracts a WHERE a.offering_id=o.id AND a.activated_at<=o.published_at)`, nil
}

// CurrentEligibilitySQL is safe to embed in an authorization statement. The
// selected predicate still rechecks availability in that statement's snapshot.
func CurrentEligibilitySQL(ctx context.Context, db interface {
	QueryRow(context.Context, string, ...any) pgx.Row
}) (string, error) {
	return publicCatalogQuery(ctx, db)
}

func ReadActivation(ctx context.Context, db quoteReader, modelID string, now time.Time) (Activation, error) {
	return readActivation(ctx, db, modelID, now, false)
}

func ReadActivationByOffering(ctx context.Context, db quoteReader, offeringID string, now time.Time) (Activation, error) {
	return readActivation(ctx, db, offeringID, now, true)
}

func readActivation(ctx context.Context, db quoteReader, modelID string, now time.Time, byOffering bool) (Activation, error) {
	return readActivationWithSchema(ctx, db, modelID, now, byOffering, nil)
}

func readActivationWithSchema(ctx context.Context, db quoteReader, modelID string, now time.Time, byOffering bool, schema *AdmissionSchema) (Activation, error) {
	var a Activation
	if !validIdentifier(modelID, 160) || now.IsZero() || (byOffering && !validCatalogUUID(modelID)) {
		return a, ErrReviewUnavailable
	}
	var available, current bool
	var err error
	if schema != nil {
		available, current = schema.Activation, schema.Current
	} else {
		available, err = activationAvailable(ctx, db)
		if err != nil {
			return a, ErrCatalogStorage
		}
		if available {
			current, err = currentConfigurationAvailable(ctx, db)
			if err != nil {
				return a, ErrCatalogStorage
			}
		}
	}
	if !available {
		return a, ErrReviewUnavailable
	}
	if current {
		cfg, err := readCurrentActivationForIdentity(ctx, db, modelID, now, byOffering)
		if !errors.Is(err, ErrReviewUnavailable) {
			return cfg, err
		}
	}
	predicate, previous := legacyPublicModelIDFilter, `o.id=public.offering_id_for_legacy_model_key($1)`
	if byOffering {
		predicate, previous = publicOfferingIDFilter, `o.id=($1::text)::uuid`
	}
	query := `SELECT a.id::text,o.capability,a.endpoint_type,a.credential_scope,a.upstream_model_id,
		COALESCE(a.max_points::text,''),a.constraints_json,p.upstream_reference->'upstream_spec',p.pricing_rule,
		p.id::text,o.id::text,p.version_no,p.effective_at,p.retired_at,p.upstream_reference` + currentActivationFrom + predicate + ` AND a.credential_scope<>'` + AICostCatalogScope + `'`
	if current {
		query += missingCurrentConfigurationSQL + ` AND a.credential_scope<>'channel:xiaoxiao'`
	}
	if _, lock := db.(pgx.Tx); lock {
		query += ` FOR SHARE OF p`
	}
	var retired *time.Time
	err = db.QueryRow(ctx, query, now, modelID).Scan(&a.ID, &a.Capability, &a.Endpoint, &a.CredentialScope,
		&a.UpstreamModel, &a.MaxPoints, &a.Constraints, &a.Catalog, &a.RuleJSON, &a.Price.ID, &a.Price.OfferingID,
		&a.Price.Number, &a.Price.EffectiveAt, &retired, &a.PriceSource)
	if errors.Is(err, pgx.ErrNoRows) {
		if current {
			cfg, err := readCurrentActivationForIdentity(ctx, db, modelID, now, byOffering)
			if !errors.Is(err, ErrReviewUnavailable) {
				return cfg, err
			}
		}
		var activated bool
		if e := db.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM public.model_offerings o
			WHERE `+previous+` AND (to_jsonb(o)->>'channel_scope'='channel:xiaoxiao'
			OR EXISTS (SELECT 1 FROM public.model_activation_contracts a
				WHERE a.offering_id=o.id AND a.activated_at<=o.published_at)))`, modelID).Scan(&activated); e != nil {
			return Activation{}, ErrCatalogStorage
		}
		if activated {
			return Activation{}, ErrActivationConfiguration
		}
		return Activation{}, ErrReviewUnavailable
	}
	if err != nil || strictJSON(a.RuleJSON, &a.Price.Rule) != nil || !validCatalogUUID(a.ID) {
		return Activation{}, ErrCatalogStorage
	}
	if publicationOnly(a.Constraints) {
		return Activation{}, ErrActivationConfiguration
	}
	if retired != nil {
		a.Price.RetiredAt = *retired
	}
	return a, nil
}

func insertActivation(ctx context.Context, tx pgx.Tx, operatorID string, prepared preparedActivation) error {
	a := prepared.Activation
	id, err := catalogUUID()
	if err != nil {
		return err
	}
	_, err = tx.Exec(ctx, `INSERT INTO public.model_activation_contracts
		(id,offering_id,price_version_id,source_snapshot_id,credential_scope,upstream_model_id,endpoint_type,
		 constraints_json,public_parameters,public_price_rule,max_points,activated_by)
		VALUES ($1,$2,$3,$4,$5,$6,$7,$8,$9,$10,NULLIF($11,'')::numeric,$12) ON CONFLICT DO NOTHING`,
		id, a.Price.OfferingID, a.Price.ID, prepared.SourceSnapshotID, a.CredentialScope, a.UpstreamModel, a.Endpoint,
		a.Constraints, prepared.params, prepared.publicRule, a.MaxPoints, operatorID)
	return err
}

type publishedPriceActivation struct {
	preparedActivation
}

// Reprice the running contract, not the latest saved template. A template
// saved for later use must not become live as a side effect of editing markup.
func preparePublishedPriceActivation(ctx context.Context, tx pgx.Tx, offeringID, versionID string, currentVersion int, input PriceDraftInput, source PriceSource) (publishedPriceActivation, error) {
	var live publishedPriceActivation
	a := &live.Activation
	err := tx.QueryRow(ctx, `SELECT a.id::text,o.capability,a.endpoint_type,a.credential_scope,a.upstream_model_id,
		a.source_snapshot_id::text,a.constraints_json,a.public_parameters,a.public_price_rule,COALESCE(a.max_points::text,'')
		FROM public.model_offerings o JOIN public.model_activation_contracts a
		ON a.id=public.current_model_activation_id(o.id,o.upstream_snapshot_id,o.upstream_model_id,o.published_at,clock_timestamp())
		JOIN public.price_versions p ON p.id=a.price_version_id WHERE o.id=$1 AND p.version_no=$2`, offeringID, currentVersion).
		Scan(&a.ID, &a.Capability, &a.Endpoint, &a.CredentialScope, &a.UpstreamModel, &live.SourceSnapshotID,
			&a.Constraints, &live.params, &live.publicRule, &a.MaxPoints)
	if errors.Is(err, pgx.ErrNoRows) {
		return live, &ActivationBlocker{Reason: "没有可更新的当前上架合同，请先核对模型及已生效的售价。"}
	}
	if err != nil {
		return live, err
	}
	a.Price = pricing.Version{ID: versionID, OfferingID: offeringID, Number: currentVersion + 1, Rule: input.Rule}
	if !publicationOnly(a.Constraints) {
		endpoint, _, _, publicRule, maximum, err := activationConfiguration(a.Capability, a.CredentialScope, source, input.Rule)
		if err != nil || endpoint != a.Endpoint {
			return live, &ActivationBlocker{Reason: "新售价与当前调用或计费配置不兼容，已保留原售价。"}
		}
		a.MaxPoints, live.publicRule = maximum, publicRule
		if a.Capability != "text" && VideoUpscaleResolution(source.ModelID) == "" {
			if _, err := activationValidationContract(*a); err != nil {
				return live, &ActivationBlocker{Reason: "新售价无法用于当前报价参数，已保留原售价。"}
			}
		}
	}
	return live, nil
}

func (live publishedPriceActivation) apply(ctx context.Context, tx pgx.Tx, operatorID string) error {
	offeringID, priceID := live.Activation.Price.OfferingID, live.Activation.Price.ID
	if err := insertActivation(ctx, tx, operatorID, live.preparedActivation); err != nil {
		return err
	}
	if _, err := tx.Exec(ctx, `UPDATE public.model_offerings SET published_at=clock_timestamp(),updated_at=clock_timestamp(),updated_by=$2
		WHERE id=$1 AND status='published'`, offeringID, operatorID); err != nil {
		return err
	}
	var active bool
	if err := tx.QueryRow(ctx, `SELECT a.price_version_id=$2::uuid FROM public.model_offerings o
		JOIN public.model_activation_contracts a ON a.id=public.current_model_activation_id(o.id,o.upstream_snapshot_id,o.upstream_model_id,o.published_at,clock_timestamp())
		WHERE o.id=$1`, offeringID, priceID).Scan(&active); err != nil || !active {
		return ErrCatalogStorage
	}
	return nil
}

// ApplyPublishedConfiguration appends an immutable execution contract for
// the same offering and price, then advances the public selector. The caller
// holds the offering row lock and has saved the revision in this transaction.
func ApplyPublishedConfiguration(ctx context.Context, tx pgx.Tx, operatorID, offeringID string, version int64, raw json.RawMessage) error {
	var currentPrice string
	err := tx.QueryRow(ctx, `SELECT a.price_version_id::text FROM public.model_offerings o
		JOIN public.model_activation_contracts a ON a.id=public.current_model_activation_id(o.id,o.upstream_snapshot_id,o.upstream_model_id,o.published_at,clock_timestamp())
		WHERE o.id=$1 AND o.status='published'`, offeringID).Scan(&currentPrice)
	if errors.Is(err, pgx.ErrNoRows) {
		return &ActivationBlocker{Reason: "已上架模型没有可更新的执行合同，请先核对当前上架配置。"}
	}
	if err != nil {
		return ErrCatalogStorage
	}
	candidate, err := loadActivationCandidate(ctx, tx, offeringID)
	if errors.Is(err, ErrOfferingUnavailable) || err == nil && (candidate.PriceID != currentPrice || !candidate.PriceMatches) {
		return &ActivationBlocker{Reason: "当前生效售价不可用，无法保存上架配置。"}
	}
	if err != nil {
		return ErrCatalogStorage
	}
	prepared, err := candidate.prepare()
	if errors.Is(err, ErrActivationConfiguration) {
		return nil // Template is saved; no playable contract to replace.
	}
	if err != nil {
		return err
	}
	config := textPublicationConfig{Required: true, Independent: true, MediaIndependent: true, Version: version, Spec: raw}
	if !config.applyIfCompatible(&prepared) {
		// Save the editable template without changing the active contract.
		return nil
	}
	if err := insertActivation(ctx, tx, operatorID, prepared); err != nil {
		return ErrCatalogStorage
	}
	if _, err := tx.Exec(ctx, `UPDATE public.model_offerings SET published_at=clock_timestamp(),updated_at=clock_timestamp(),updated_by=$2
		WHERE id=$1 AND status='published'`, offeringID, operatorID); err != nil {
		return ErrCatalogStorage
	}
	var active bool
	if err := tx.QueryRow(ctx, `SELECT COALESCE(a.constraints_json->>'platform_text_config_version',a.constraints_json->>'platform_media_config_version','')=$2
		FROM public.model_offerings o JOIN public.model_activation_contracts a ON a.id=public.current_model_activation_id(o.id,o.upstream_snapshot_id,o.upstream_model_id,o.published_at,clock_timestamp())
		WHERE o.id=$1`, offeringID, strconv.FormatInt(version, 10)).Scan(&active); err != nil || !active {
		return ErrCatalogStorage
	}
	return nil
}

var ErrActivationConfiguration = errors.New("model has no executable pricing and request configuration")

// ActivationBlocker contains a server-authored, operator-safe explanation.
type ActivationBlocker struct{ Reason string }

func (e *ActivationBlocker) Error() string { return e.Reason }
func (e *ActivationBlocker) Unwrap() error { return ErrActivationConfiguration }

var ErrActivationMigrationRequired = errors.New("required model activation or diagnostics migration is missing")

const publicationMigrationQuery = `SELECT EXISTS (SELECT 1 FROM public.schema_migrations WHERE version=40)`

func setOfferingActivatedTx(ctx context.Context, tx pgx.Tx, operatorID, offeringID string, verify func(context.Context, string, string) error) error {
	var status string
	err := tx.QueryRow(ctx, `SELECT status FROM public.model_offerings WHERE id=$1 FOR UPDATE`, offeringID).Scan(&status)
	if errors.Is(err, pgx.ErrNoRows) {
		return ErrCatalogNotFound
	}
	if err != nil {
		return err
	}
	if status == "published" {
		return nil // Never rewrite the activation or timestamp of a historical listing.
	}
	if status != "draft" && status != "unpublished" {
		return ErrOfferingUnavailable
	}
	// Older databases still require a probe in the publication trigger.
	var available bool
	if err := tx.QueryRow(ctx, publicationMigrationQuery).Scan(&available); err != nil {
		return err
	}
	if !available {
		return ErrActivationMigrationRequired
	}
	candidate, err := loadActivationCandidate(ctx, tx, offeringID)
	if err != nil {
		return err
	}
	if candidate.Scope == XiaoxiaoCatalogScope {
		return ErrActivationMigrationRequired
	}
	prepared, err := candidate.preparePublication()
	if err != nil {
		return err
	}
	if publicationOnly(prepared.Activation.Constraints) {
		return &ActivationBlocker{Reason: "请保存平台能转发和计费的请求接口配置。无需进行连通性测试。"}
	}
	if candidate.Capability == "text" || candidate.Capability == "video_generation" || candidate.Capability == "image_generation" || candidate.Capability == "image_edit" {
		var hasBinding bool
		if err := tx.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM public.schema_migrations WHERE version=43)`).Scan(&hasBinding); err != nil {
			return err
		}
		if hasBinding {
			// One statement reads a completed immutable revision. Do not acquire
			// the template advisory lock while holding the offering row: saves
			// obtain those locks in the opposite order via the foreign key.
			var config textPublicationConfig
			if err := tx.QueryRow(ctx, textPublicationConfigSQL, offeringID, candidate.PriceID).Scan(&config); err != nil {
				return err
			}
			config.applyIfCompatible(&prepared)
		}
	}
	if verify != nil {
		if err := verify(ctx, candidate.Scope, candidate.UpstreamModel); err != nil {
			return &catalogVisibilityError{err: err}
		}
	}
	if err := insertActivation(ctx, tx, operatorID, prepared); err != nil {
		return err
	}
	_, err = tx.Exec(ctx, `UPDATE public.model_offerings SET status='published',listed_at=NULL,
		published_at=clock_timestamp(),updated_at=clock_timestamp(),updated_by=$2 WHERE id=$1`, offeringID, operatorID)
	return err
}

func activationConfiguration(capability, scope string, source PriceSource, rule pricing.Rule) (string, []byte, []byte, string, string, error) {
	return activationConfigurationForTemplate(capability, scope, source, rule, false)
}

func activationConfigurationForTemplate(capability, scope string, source PriceSource, rule pricing.Rule, configuredVideo bool) (string, []byte, []byte, string, string, error) {
	return activationConfigurationForOperator(capability, scope, source, rule, configuredVideo, "")
}

// operatorAdapter is selected in the saved template, never inferred from a model name.
func activationConfigurationForOperator(capability, scope string, source PriceSource, rule pricing.Rule, configuredVideo bool, operatorAdapter string) (string, []byte, []byte, string, string, error) {
	invalid := func() (string, []byte, []byte, string, string, error) {
		return "", nil, nil, "", "", ErrActivationConfiguration
	}
	unsupported := func(reason string) (string, []byte, []byte, string, string, error) {
		return "", nil, nil, "", "", fmt.Errorf("%w: %s", ErrActivationConfiguration, reason)
	}
	b := source.AICostBilling
	if source.BillingMode == BillingResponseUsage && (source.LedgerOnly || !SupportsResponseBilling(capability, rule.Unit)) {
		return invalid()
	}
	if source.Provider != "aicost" || b == nil || source.PriceMultiplier == "" || b.QuotaPerUSD == 0 || !SupportsDispatchBilling(capability, rule.Unit, true) {
		return invalid()
	}
	group := b.Group
	if group == "" {
		group = source.Group
	}
	if !MatchesAICostExitScope(scope, capability, group) || group == "" || (scope != AICostPrimaryScope && !validIdentifier(scope, 120)) {
		return invalid()
	}
	if rate := aicostCatalogDecimal(b.PointsPerUSD); rate == nil || rate.Sign() <= 0 {
		return invalid()
	}
	if _, err := b.MarkupMultiplier(group, source.PriceMultiplier); err != nil {
		return invalid()
	}
	if source.LedgerOnly {
		expected, referenceGroup, err := b.ledgerOnlyPricingRule(source.Specification, source.PriceMultiplier)
		// The preview group's choice is deterministic; execution may use a
		// server-selected eligible dedicated group instead.
		if err != nil || expected != rule || referenceGroup != source.Group || capability != "text" {
			return invalid()
		}
	}
	decoded, err := DecodeAICostDispatchPricing(source.Specification, group, b.QuotaPerUSD, source.LedgerOnly)
	var spec aicostModelSpec
	if err != nil || decoded.Unit() != rule.Unit || json.Unmarshal(source.Specification, &spec) != nil || operatorAdapter != "" && spec.ID != source.ModelID ||
		!source.LedgerOnly && operatorAdapter == "" && !spec.allowsDraft(capability, group, rule.Unit) ||
		spec.BillingSource == "operator-unpriced-media" && !spec.allowsDraft(capability, group, rule.Unit) {
		return invalid()
	}
	contract := map[string]any{"aicost_billing": map[string]any{"group": group, "quota_per_usd": b.QuotaPerUSD}}
	if source.LedgerOnly {
		contract["aicost_billing"].(map[string]any)["ledger_only"] = true
	}
	endpoint, ruleText, maximum := capability, "", ""
	public := map[string]any{}
	params := map[string]pricing.ParameterSpec{}
	var maxUnits uint64 = 1
	switch capability {
	case "text":
		endpoint = "chat"
		if operatorAdapter == "text" {
			// The template supplies the protocols below; only retain the gateway's
			// output safety ceiling while constructing the billing contract.
			contract["activation_max_output_tokens"] = 4096
			public["stream"] = true
			break
		}
		switch source.TextWireProtocol {
		case "openai_responses", "gemini_generate_content":
			if !spec.supportsNativeTextWire(source.TextWireProtocol) {
				return unsupported("目录未声明该型号支持所选原生文本协议")
			}
			contract["text_wire_protocol"] = source.TextWireProtocol
		case "":
			wires := spec.nativeTextWires()
			if len(wires) == 0 {
				return unsupported("目录未声明可用的文本协议，或该型号实际属于媒体能力")
			}
			contract["text_wire_protocols"] = wires
		default:
			return invalid()
		}
		contract["activation_max_output_tokens"] = 4096
		public["stream"] = true
	case "image_generation", "image_edit":
		if source.ModelID != spec.ID {
			return invalid()
		}
		if operatorAdapter == "openai_image" || operatorAdapter == "gemini_image" {
			contract["result_hosts"] = []string{"aicost.me"}
			if operatorAdapter == "gemini_image" {
				contract["image_wire_protocol"] = "gemini_generate_content"
			}
			public["n"] = 1
			params["n"] = pricing.ParameterSpec{Minimum: 1, Maximum: 1}
			break
		}
		var imageContract map[string]any
		imageContract, public, params, err = imageConfiguration(spec, capability)
		if err != nil {
			return "", nil, nil, "", "", err
		}
		for k, v := range imageContract {
			contract[k] = v
		}
	case "video_generation":
		if resolution := VideoUpscaleResolution(spec.ID); resolution != "" {
			if source.ModelID != spec.ID || !spec.videoUpscaleWire() || source.MediaInputTransport != "" && source.MediaInputTransport != "url" {
				return invalid()
			}
			// The source's duration is not a caller-controlled parameter. Preserve
			// the Second billing rule but do not create a quote or reservation cap.
			contract["video_upscale"] = resolution
			contract["media_input_transport"] = "url"
			contract["raw_video_sources"] = map[string]uint{"videos": 1}
			contract["result_hosts"] = []string{"aicost.me"}
			public["mode"] = videoUpscaleMode
			public["resolution"] = resolution
			public["fps"] = map[string]any{"values": []int{30, 60, 120, 240}, "default": 30}
			public["videos"] = map[string]any{"required": true, "minimum": 1, "maximum": 1, "format": "MP4 / MOV", "transport": "multipart"}
			ruleText = videoUpscalePublicRule
			break
		}
		contract["video_duration_as"] = "duration"
		if configuredVideo && operatorAdapter == "aicost_video" {
			contract["result_hosts"] = []string{"aicost.me"}
			if rule.Unit == pricing.Second {
				params["count"] = pricing.ParameterSpec{Minimum: videoduration.MinimumSeconds, Maximum: videoduration.MaximumSeconds}
			}
			break
		}
		if spec.verifiedVideoWire() {
			_, resolution := verifiedVideoSpec(spec.ID)
			contract["result_hosts"] = []string{"aicost.me"}
			params["resolution"] = pricing.ParameterSpec{Values: []string{resolution}}
			params["aspect_ratio"] = pricing.ParameterSpec{Values: []string{"16:9"}}
			public["resolution"], public["aspect_ratio"] = resolution, "16:9"
			if rule.Unit == pricing.Second {
				params["count"] = pricing.ParameterSpec{Minimum: videoduration.MinimumSeconds, Maximum: videoduration.MaximumSeconds}
				public["count"] = map[string]any{"minimum": videoduration.MinimumSeconds, "maximum": videoduration.MaximumSeconds, "required": true}
			}
			if documentedSeedanceReferenceImage(spec.ID) {
				contract["video_reference_image"] = true
				contract["video_image_field"] = "images"
				public["reference_image"] = true
			}
		}
		if !spec.verifiedVideoWire() {
			// The supplier's Seedance API documentation specifies /v1/videos for
			// this series even where its distributor directory labels a model openai.
			// Keep the raw label. On this known generation path, per-second quotes
			// are based on the request; the provider decides acceptable durations.
			seedance := source.ModelID == "seedance2.5-full-720p"
			isSeedance := strings.HasPrefix(spec.ID, "seedance2.") || strings.HasPrefix(spec.ID, "seedance-2.")
			// H3 uses the same documented endpoint. Keep this exact priced
			// variant on prompt-only defaults; its catalog differs from the example.
			minimax := spec.ID == "minimax-h3-768p-930-8-22" && rule.Unit == pricing.Request
			documentedVideo := spec.ID == source.ModelID && spec.Type == "video" &&
				slices.Contains(spec.EndpointTypes, "openai") && (isSeedance || strings.HasPrefix(spec.ID, "wan3.0-") || minimax) &&
				(rule.Unit == pricing.Request || rule.Unit == pricing.Second)
			if !configuredVideo && !slices.Contains(spec.EndpointTypes, "openai-video") && !documentedVideo {
				return unsupported("缺少该型号的视频请求或源素材适配")
			}
			contract["result_hosts"] = []string{"aicost.me"}
			if rule.Unit == pricing.Second && documentedSeedanceReferenceImage(spec.ID) || rule.Unit == pricing.Request && documentedWanReferenceImage(spec.ID) {
				contract["video_reference_image"] = true
				contract["video_image_field"] = "images"
				public["reference_image"] = true
			}
			if seedance && !spec.verifiedVideoWire() {
				contract["video_reference_image"] = true
				public["resolution"] = "720p"
				public["reference_image"] = true
				params["resolution"] = pricing.ParameterSpec{Values: []string{"720p"}}
			}
			if spec.ID == "seedance-2.0-lec-720p" && rule.Unit == pricing.Request {
				// Verified single-reference multipart run and matching ledger entry.
				// Do not inherit the Seedance family's other reference types.
				contract["video_reference_image"] = true
				contract["video_image_field"] = "images"
				public["reference_image"] = true
			}
			if rule.Unit == pricing.Request {
				// Use exact per-model evidence from the catalog and AICost video
				// documentation. Do not enable source video on per-second contracts.
				var sources map[string]uint
				switch spec.ID {
				case "seedance-2.0-lec-720p":
					sources = map[string]uint{"images": 1}
				case "seedance2.5-full-720p":
					sources = map[string]uint{"images": 30, "videos": 10, "audios": 10}
				case "wan3.0-720p-3", "wan3.0-1080p-4":
					sources = map[string]uint{"images": 10, "reference_images": 10, "videos": 5, "audios": 5}
				case "minimax-h3-768p-930-8-22":
					// Use the smaller of the variant and documented family limits.
					sources = map[string]uint{"reference_images": 5, "start_frame": 1, "end_frame": 1, "audio_reference": 3}
				}
				if len(sources) > 0 {
					contract["raw_video_sources"] = sources
				}
			}
			if rule.Unit != pricing.Second {
				public["prompt"] = "text"
			}
		}
		if !spec.verifiedVideoWire() && source.ModelID == "test" && rule.Unit == pricing.Second {
			minimumSeconds, maximumSeconds := uint64(videoduration.MinimumSeconds), uint64(videoduration.MaximumSeconds)
			params["count"] = pricing.ParameterSpec{Minimum: minimumSeconds, Maximum: maximumSeconds}
			public["count"] = map[string]any{"minimum": minimumSeconds, "maximum": maximumSeconds, "required": true}
		} else if !spec.verifiedVideoWire() {
			minimumSeconds, maximumSeconds := uint64(videoduration.MinimumSeconds), uint64(videoduration.MaximumSeconds)
			params["count"] = pricing.ParameterSpec{Minimum: minimumSeconds, Maximum: maximumSeconds}
			public["count"] = map[string]any{"minimum": minimumSeconds, "maximum": maximumSeconds, "required": true}
		}
	default:
		return invalid()
	}
	upscale := ruleText == videoUpscalePublicRule
	requestSeconds := capability == "video_generation" && rule.Unit == pricing.Second && !upscale
	if requestSeconds {
		maxUnits = videoduration.MaximumSeconds
		if _, err := pricing.Calculate(rule, pricing.Usage{Seconds: maxUnits}); err != nil {
			return invalid()
		}
		public["duration_note"] = "统一支持 5–15 秒；按请求时长预占，实扣以核对后的上游账单为准。"
	}
	switch rule.Unit {
	case pricing.Request, pricing.Second:
		if upscale {
			break
		}
		usage := pricing.Usage{Requests: 1}
		rate, label := rule.PerRequest, " / 次"
		if rule.Unit == pricing.Second {
			usage = pricing.Usage{Seconds: maxUnits}
			rate, label = rule.PerSecond, " / 秒"
		}
		charge, err := pricing.Calculate(rule, usage)
		if err != nil {
			return invalid()
		}
		maximum = charge.String()
		ruleText = "约 " + rate + " 积分" + label + "，按实际用量结算"
		if capability != "text" {
			quote := map[string]any{"fixed_maximum": maxUnits, "platform_maximum": maxUnits, "parameters": params}
			if requestSeconds {
				quote["request_seconds"] = true
			}
			if capability == "video_generation" && !configuredVideo && spec.verifiedVideoWire() && rule.Unit == pricing.Request {
				_, resolution := verifiedVideoSpec(spec.ID)
				quote["fixed_maximum"], quote["platform_maximum"] = 1, 1
				quote["parameters"] = map[string]any{
					"count":        map[string]any{"minimum": 1, "maximum": 1, "required": true},
					"resolution":   map[string]any{"values": []string{resolution}, "required": true},
					"aspect_ratio": map[string]any{"values": []string{"16:9"}, "required": true},
				}
			}
			contract["quote_contract"] = quote
		}
	case pricing.Token:
		ruleText = publicTokenRateRule(rule)
	case pricing.Tiered:
		ruleText = TieredPublicRule
	default:
		return invalid()
	}
	if source.MediaInputTransport != "" && operatorAdapter == "" {
		if source.MediaInputTransport != "multipart" && source.MediaInputTransport != "url" {
			return invalid()
		}
		if capability != "video_generation" && capability != "image_edit" {
			return invalid()
		}
		if source.MediaInputTransport == "url" && contract["image_wire_protocol"] == "gemini_generate_content" {
			return invalid()
		}
		contract["media_input_transport"] = source.MediaInputTransport
	}
	constraintJSON, err := json.Marshal(contract)
	if err != nil {
		return invalid()
	}
	publicJSON, err := json.Marshal(public)
	if err != nil {
		return invalid()
	}
	return endpoint, constraintJSON, publicJSON, ruleText, maximum, nil
}

// imageConfiguration selects the dispatch protocol and parameters for an
// already trusted catalog row. Publication and billing are validated separately.
func imageConfiguration(spec aicostModelSpec, capability string) (contract map[string]any, public map[string]any, params map[string]pricing.ParameterSpec, err error) {
	var want string
	switch capability {
	case "image_generation":
		want = "image-generation"
	case "image_edit":
		want = "image-edit"
	default:
		return nil, nil, nil, ErrActivationConfiguration
	}
	documentedImage := capability == "image_generation" && spec.documentedOpenAIImageWire()
	verifiedImage := capability == "image_generation" && spec.verifiedImageWire()
	geminiImage := spec.documentedGeminiImageWire() || verifiedImage && spec.ID == "gemini-nano-banana-2.1"
	if !slices.Contains(spec.EndpointTypes, want) && !documentedImage && !geminiImage && !verifiedImage {
		return nil, nil, nil, fmt.Errorf("%w: 图片请求路径或请求体未适配该型号", ErrActivationConfiguration)
	}
	contract = map[string]any{"result_hosts": []string{"aicost.me"}}
	public = map[string]any{}
	params = map[string]pricing.ParameterSpec{}
	if geminiImage {
		contract["image_wire_protocol"] = "gemini_generate_content"
		public["resolution"] = "1024x1024"
	}
	if spec.ID == draftImageModel || documentedImage || verifiedImage && !geminiImage {
		settings := fixedDraftImageSettings()
		if documentedImage {
			settings.Size, settings.OutputFormat = "1024x1024", "gif"
		}
		if verifiedImage {
			settings.Size, settings.OutputFormat = verifiedOpenAIImageSize(spec.ID), "png"
		}
		for k, v := range draftImageParameters(settings) {
			public[k] = v
			if s, ok := v.(string); ok {
				params[k] = pricing.ParameterSpec{Values: []string{s}}
			} else {
				params[k] = pricing.ParameterSpec{Minimum: 1, Maximum: 1}
			}
		}
	} else {
		public["n"] = 1
		params["n"] = pricing.ParameterSpec{Minimum: 1, Maximum: 1}
	}
	return contract, public, params, nil
}

func documentedWanReferenceImage(id string) bool {
	return id == "wan3.0-720p-3" || id == "wan3.0-1080p-4"
}

// These rows explicitly advertise image references in the priced catalog.
// Send a one-element array using the official family image-to-video example.
func documentedSeedanceReferenceImage(id string) bool {
	switch id {
	case "seedance-2.5-480p-2", "seedance-2.5-720p-2", "seedance2.5-bl-480p", "seedance2.5-bl-720p", "seedance2.5-wd-480p", "seedance2.5-wd-720p":
		return true
	default:
		return false
	}
}
