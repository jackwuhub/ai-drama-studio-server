package models

import (
	"context"
	"encoding/json"
	"errors"
	"math"

	"ai-drama-studio-server/internal/pricing"
	"github.com/jackc/pgx/v5"
)

// HasPublicationContract requires a stored route, not a legacy display-only marker.
func (c CurrentConfiguration) HasPublicationContract() bool {
	var rule pricing.Rule
	var source PriceSource
	return c.EndpointType != "" && c.PublicPriceRule != "" && isConfigObject(c.ExecutionConstraints) && isConfigObject(c.PublicParameters) &&
		!publicationOnly(c.ExecutionConstraints) && connectivityWire(c.EndpointType, c.ExecutionConstraints) != "" &&
		strictJSON(c.UpstreamReference, &source) == nil && validCatalogUUID(source.SnapshotID) && source.ModelID != "" &&
		strictJSON(c.PricingRule, &rule) == nil && string(rule.Unit) == c.BillingUnit && validateListingRule(rule) == nil
}

func isConfigObject(raw []byte) bool {
	var fields map[string]json.RawMessage
	return json.Unmarshal(raw, &fields) == nil && fields != nil
}

const currentConfigurationIdentitySQL = `SELECT o.id::text,o.capability,COALESCE(o.upstream_snapshot_id::text,''),
	COALESCE(o.channel_scope,s.source_scope,''),o.upstream_model_id,o.display_name,COALESCE(o.public_description,''),
	o.status,COALESCE(s.fetch_status='succeeded' AND s.source_scope=COALESCE(o.channel_scope,s.source_scope),false)
	FROM public.model_offerings o LEFT JOIN public.model_source_receipts s ON s.id=o.upstream_snapshot_id WHERE o.id=$1`

// Provenance is earned either by the exact spec already saved for the trusted
// source, a manual immutable receipt digest, or an exact retained catalog row.
// The trusted editor supplies PriceSource; this is not a request DTO.
const currentConfigurationVerifySourceSQL = `SELECT COALESCE(s.source_scope=$2 AND s.fetch_status='succeeded' AND $4::jsonb->>'model_name'=$3 AND (
	 (s.manual_spec_digest IS NOT NULL AND s.manual_spec_digest=sha256(convert_to(($4::jsonb)::text,'UTF8')))
	 OR (s.catalog_version='platform-owned-v1' AND $4::jsonb=jsonb_build_object('model_name',$3::text))
	 OR (s.manual_spec_digest IS NULL AND EXISTS (SELECT 1 FROM public.upstream_catalog_snapshots u
	  CROSS JOIN LATERAL jsonb_array_elements(CASE WHEN jsonb_typeof(u.payload #> '{data,models}')='array'
	  THEN u.payload #> '{data,models}' ELSE '[]'::jsonb END) spec(model)
	  WHERE u.id=s.id AND u.source_scope=s.source_scope AND u.fetch_status='succeeded'
	    AND model=$4::jsonb AND model->>'model_name'=$3))),false)
	FROM public.model_source_receipts s WHERE s.id=$1`

// PrepareCurrentConfiguration derives the saving/publication projection from
// the *final* template and price, never from an older activation. The caller
// holds the offering row lock; if it is rebinding a draft to a new receipt,
// that update must already be visible in this transaction. During adoption,
// current may be a revision-zero value holding only the offering ID and a
// legacy price with a populated, previously verified channel scope.
func PrepareCurrentConfiguration(ctx context.Context, db quoteReader, current, next CurrentConfiguration, forPublication bool) (CurrentConfiguration, error) {
	return prepareCurrentConfiguration(ctx, db, current, next, forPublication, false, true)
}

// PrepareEditableConfiguration preserves incomplete drafts without manufacturing
// a publication state. Published models must keep a real route.
func PrepareEditableConfiguration(ctx context.Context, db quoteReader, current, next CurrentConfiguration, executable bool) (CurrentConfiguration, error) {
	return prepareCurrentConfiguration(ctx, db, current, next, false, true, executable)
}

// RebuildLegacyPublication requires the existing saved settings to produce a real route.
func RebuildLegacyPublication(ctx context.Context, db quoteReader, current CurrentConfiguration) (CurrentConfiguration, error) {
	return prepareCurrentConfiguration(ctx, db, current, current, true, true, true)
}

func prepareCurrentConfiguration(ctx context.Context, db quoteReader, current, next CurrentConfiguration, forPublication, editor, executable bool) (CurrentConfiguration, error) {
	if !validCatalogUUID(next.OfferingID) || current.OfferingID != "" && current.OfferingID != next.OfferingID ||
		current.Revision < 0 || current.Revision == math.MaxInt64 {
		return CurrentConfiguration{}, ErrCatalogInput
	}
	var c activationCandidate
	var status string
	var receiptMatches bool
	err := db.QueryRow(ctx, currentConfigurationIdentitySQL, next.OfferingID).Scan(&c.OfferingID, &c.Capability, &c.SnapshotID,
		&c.Scope, &c.UpstreamModel, &c.Name, &c.Description, &status, &receiptMatches)
	if errors.Is(err, pgx.ErrNoRows) || err == nil && status != "draft" && status != "unpublished" && status != "published" {
		return CurrentConfiguration{}, ErrOfferingUnavailable
	}
	if err != nil {
		return CurrentConfiguration{}, err
	}
	strict := c.Scope != XiaoxiaoCatalogScope && (forPublication || status == "published")

	clearCurrentConfigurationProjection(&next)
	if len(next.Specification) > 0 && !isConfigObject(next.Specification) {
		return CurrentConfiguration{}, ErrCatalogInput
	}
	if next.BillingUnit == "" && len(next.PricingRule) == 0 && len(next.UpstreamReference) == 0 {
		if strict {
			return CurrentConfiguration{}, &ActivationBlocker{Reason: "请先保存有效的平台售价，再上架或更新已上架模型。"}
		}
		return next, nil
	}
	if platformOwnedSpecification(next.Specification) {
		var rule pricing.Rule
		if strictJSON(next.PricingRule, &rule) != nil || string(rule.Unit) != next.BillingUnit || !receiptMatches {
			return CurrentConfiguration{}, ErrActivationConfiguration
		}
		next, err = PlatformPriceTerms(next, rule, c.SnapshotID, c.UpstreamModel)
		if err != nil {
			return CurrentConfiguration{}, err
		}
	}
	if platformOwnedSpecification(next.Specification) {
		var rule pricing.Rule
		if strictJSON(next.PricingRule, &rule) != nil || !validatePlatformMediaTotal(c.Capability, rule) {
			return CurrentConfiguration{}, &ActivationBlocker{Reason: "图片和视频的计价规则无效，请检查价格配置。"}
		}
	}
	// The price identity expected by the legacy projection helpers is used
	// only for in-memory validation. It is not a price_version key or the
	// runtime token; the database creates that token when the row is saved.
	c.PublicID, c.PriceID, c.PriceNumber, c.PriceMatches = c.OfferingID, c.OfferingID, int(current.Revision+1), receiptMatches
	c.Unit, c.RuleJSON, c.SourceJSON = next.BillingUnit, next.PricingRule, next.UpstreamReference
	source, _, err := c.publicationPrice()
	if err != nil {
		return CurrentConfiguration{}, &ActivationBlocker{Reason: "售价不完整，或其来源与当前上游模型不一致。"}
	}
	if platformOwnedSpecification(next.Specification) && receiptMatches {
		// The receipt identifies the route only. No supplier price or catalog
		// specification is consulted for a platform-owned price.
		next.VerifiedChannelScope = c.Scope
	} else if sameCurrentPriceOrigin(current, source) {
		next.VerifiedChannelScope = current.VerifiedChannelScope
	} else {
		var verified bool
		err := db.QueryRow(ctx, currentConfigurationVerifySourceSQL, c.SnapshotID, c.Scope, c.UpstreamModel, json.RawMessage(source.Specification)).Scan(&verified)
		if err != nil && !errors.Is(err, pgx.ErrNoRows) {
			return CurrentConfiguration{}, err
		}
		if verified && (source.Provider == "aicost" && c.Scope != XiaoxiaoCatalogScope || source.Provider == xiaoxiaoPriceProvider && c.Scope == XiaoxiaoCatalogScope) {
			next.VerifiedChannelScope = c.Scope
		} else {
			return CurrentConfiguration{}, &ActivationBlocker{Reason: "无法验证售价引用的上游型号或来源目录。"}
		}
	}
	if next.VerifiedChannelScope != "" && next.VerifiedChannelScope != c.Scope {
		return CurrentConfiguration{}, &ActivationBlocker{Reason: "售价与当前渠道的来源不一致。"}
	}
	if executable {
		prepared, err := deriveCurrentConfiguration(c, current, next, status == "published" && strict, editor, source)
		if err == nil && prepared.HasPublicationContract() {
			if _, visible := reviewedPublicModelWithUpscale(c.OfferingID, c.PublicID, c.Name, c.Description, c.Capability,
				prepared.PublicParameters, prepared.BillingUnit, prepared.PublicPriceRule, prepared.MaxPoints,
				resolvedPublicUpscale(c.UpstreamModel, prepared.ExecutionConstraints)); visible {
				return prepared, nil
			}
		}
		if err == nil {
			err = ErrActivationConfiguration
		}
		if (!editor && c.Scope != XiaoxiaoCatalogScope) || !errors.Is(err, ErrActivationConfiguration) {
			return prepared, err
		}
		if strict {
			var blocker *ActivationBlocker
			if errors.As(err, &blocker) {
				return CurrentConfiguration{}, err
			}
		}
	}
	if strict {
		return CurrentConfiguration{}, &ActivationBlocker{Reason: "请保存平台能转发和计费的请求接口配置。无需进行连通性测试。"}
	}
	return next, nil
}

func clearCurrentConfigurationProjection(next *CurrentConfiguration) {
	next.VerifiedChannelScope = ""
	next.EndpointType = ""
	next.ExecutionConstraints = nil
	next.PublicParameters = nil
	next.PublicPriceRule = ""
	next.MaxPoints = ""
}

func sameCurrentPriceOrigin(current CurrentConfiguration, next PriceSource) bool {
	var previous PriceSource
	trusted := current.Revision > 0 || current.OfferingID != "" && current.VerifiedChannelScope != ""
	return trusted && strictJSON(current.UpstreamReference, &previous) == nil &&
		previous.Provider == next.Provider && previous.SnapshotID == next.SnapshotID && previous.ModelID == next.ModelID &&
		equalCatalogJSON(previous.Specification, next.Specification)
}

func deriveCurrentConfiguration(c activationCandidate, current, next CurrentConfiguration, published, editor bool, source PriceSource) (CurrentConfiguration, error) {
	configuredVideo := c.Capability == "video_generation" && len(next.Specification) > 0
	var prepared preparedActivation
	var err error
	if platformOwnedSpecification(next.Specification) {
		prepared, err = preparePlatformExecution(c, current, next, source)
	} else if (editor || c.Scope == XiaoxiaoCatalogScope) && len(next.Specification) > 0 {
		prepared, err = prepareOperatorExecution(c, next, source, configuredVideo)
	} else {
		prepared, err = c.preparePublicationForTemplate(configuredVideo)
	}
	if err != nil {
		return CurrentConfiguration{}, err
	}
	if publicationOnly(prepared.Activation.Constraints) {
		if published && len(current.ExecutionConstraints) > 0 && !publicationOnly(current.ExecutionConstraints) {
			return CurrentConfiguration{}, &ActivationBlocker{Reason: "当前修改会使已上架模型失去可执行的调用或计费配置。"}
		}
	} else if len(next.Specification) > 0 && c.Scope != XiaoxiaoCatalogScope {
		config := textPublicationConfig{Independent: true, MediaIndependent: true, Version: current.Revision + 1, Spec: next.Specification}
		projected := prepared
		if c.Capability == "video_generation" {
			if err := freezeConfiguredVideo(&projected, config.Version, config.Spec, editor); err != nil {
				return CurrentConfiguration{}, err
			}
			prepared = projected
		} else if editor && (c.Capability == "image_generation" || c.Capability == "image_edit") {
			if err := freezeMediaConfigurationWithOperatorOptions(&projected, config.Version, config.Spec, true); err != nil {
				return CurrentConfiguration{}, err
			}
			prepared = projected
		} else if err := config.apply(&projected); err == nil {
			prepared = projected
		} else if c.Capability != "image_generation" && c.Capability != "image_edit" && c.Capability != "video_generation" {
			return CurrentConfiguration{}, err
		}
	}
	next.EndpointType = prepared.Activation.Endpoint
	next.ExecutionConstraints = prepared.Activation.Constraints
	next.PublicParameters = prepared.params
	next.PublicPriceRule = prepared.publicRule
	next.MaxPoints = prepared.Activation.MaxPoints
	return next, nil
}

func prepareOperatorExecution(c activationCandidate, next CurrentConfiguration, source PriceSource, configuredVideo bool) (preparedActivation, error) {
	var template struct {
		Capabilities []struct{ Adapter string } `json:"capabilities"`
	}
	if json.Unmarshal(next.Specification, &template) != nil || len(template.Capabilities) == 0 {
		return preparedActivation{}, ErrActivationConfiguration
	}
	adapter := template.Capabilities[0].Adapter
	switch c.Capability {
	case "text":
		adapter = "text" // The text projection applies all protocols selected by the operator.
	case "image_generation", "image_edit":
		if adapter != "openai_image" && adapter != "gemini_image" {
			return preparedActivation{}, ErrActivationConfiguration
		}
	case "video_generation":
		if adapter != "aicost_video" {
			return preparedActivation{}, ErrActivationConfiguration
		}
	default:
		return preparedActivation{}, ErrActivationConfiguration
	}
	var rule pricing.Rule
	if strictJSON(next.PricingRule, &rule) != nil {
		return preparedActivation{}, ErrActivationConfiguration
	}
	if c.Scope == XiaoxiaoCatalogScope {
		// Saved operator settings define the callable contract, including for
		// specifications created before the platform_owned marker existed.
		// Supplier catalog specifications must not narrow these settings.
		return preparePlatformExecution(c, CurrentConfiguration{}, next, source)
	}
	endpoint, constraints, params, label, maximum, err := activationConfigurationForOperator(c.Capability, c.Scope, source, rule, configuredVideo, adapter)
	if err != nil {
		return preparedActivation{}, err
	}
	return preparedActivation{OfferingConnectivityTarget: OfferingConnectivityTarget{Activation: Activation{
		Capability: c.Capability, Endpoint: endpoint, CredentialScope: c.Scope, UpstreamModel: c.UpstreamModel,
		Constraints: constraints, MaxPoints: maximum, Price: pricing.Version{ID: c.PriceID, OfferingID: c.OfferingID, Rule: rule},
	}}, params: params, publicRule: label}, nil
}
