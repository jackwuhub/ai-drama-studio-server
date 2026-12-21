package models

import (
	"context"
	"encoding/json"
	"errors"
	"slices"
	"strings"

	"ai-drama-studio-server/internal/pricing"
	"ai-drama-studio-server/internal/videoduration"
	"github.com/jackc/pgx/v5"
)

// The newest saved version is the only possible candidate. Validate its
// effective range, provenance and adapter; do not fall through to an older price.
const activationPriceProjection = `p.retired_at IS NULL AND p.effective_at<=$1
	AND p.verified_channel_scope=o.channel_scope AND p.verified_channel_scope=s.source_scope AND s.fetch_status='succeeded'
	AND p.upstream_reference->>'snapshot_id'=o.upstream_snapshot_id::text
	AND p.upstream_reference->>'model_id'=o.upstream_model_id`

const latestOfferingPriceJoin = `LEFT JOIN LATERAL (SELECT id,version_no,billing_unit,pricing_rule,upstream_reference,effective_at,retired_at,
	verified_channel_scope
	FROM public.price_versions price WHERE offering_id=o.id AND version_no IS NOT NULL ORDER BY version_no DESC LIMIT 1) p ON true`

type activationCandidate struct {
	OfferingID, Capability, PriceID, SnapshotID, Scope, UpstreamModel, Name, Description, PublicID, Unit string
	RuleJSON, SourceJSON                                                                                 []byte
	PriceNumber                                                                                          int
	PriceMatches                                                                                         bool
}

type preparedActivation struct {
	OfferingConnectivityTarget
	params     []byte
	publicRule string
}

// OfferingConnectivityTarget is the production adapter and price for a draft
// or unpublished offering, not a runtime admission or public activation.
type OfferingConnectivityTarget struct {
	Activation       Activation
	Validation       ValidationContract
	SourceSnapshotID string
	WireProtocol     string
}

func (c activationCandidate) prepare() (preparedActivation, error) {
	source, rule, err := c.publicationPrice()
	if err != nil {
		return preparedActivation{}, err
	}
	return c.prepareExecution(source, rule)
}

func (c activationCandidate) publicationPrice() (PriceSource, pricing.Rule, error) {
	var source PriceSource
	var rule pricing.Rule
	if !c.PriceMatches || !validCatalogUUID(c.PriceID) || !validCatalogUUID(c.SnapshotID) {
		return source, rule, ErrOfferingUnavailable
	}
	if strictJSON(c.SourceJSON, &source) != nil || strictJSON(c.RuleJSON, &rule) != nil || c.Unit != string(rule.Unit) ||
		source.SnapshotID != c.SnapshotID || source.ModelID != c.UpstreamModel || validateListingRule(rule) != nil {
		return source, rule, ErrOfferingUnavailable
	}
	if b := source.AICostBilling; b != nil {
		group := b.Group
		if group == "" {
			group = source.Group
		}
		if _, err := b.MarkupMultiplier(group, source.PriceMultiplier); err != nil {
			return source, rule, ErrOfferingUnavailable
		}
	}
	return source, rule, nil
}

func (c activationCandidate) preparePublication() (preparedActivation, error) {
	return c.preparePublicationForTemplate(false)
}

func (c activationCandidate) preparePublicationForTemplate(configuredVideo bool) (preparedActivation, error) {
	source, rule, err := c.publicationPrice()
	if err != nil {
		return preparedActivation{}, err
	}
	prepared, err := c.prepareExecutionForTemplate(source, rule, configuredVideo)
	if err == nil {
		return prepared, nil
	}
	if configuredVideo && VideoUpscaleResolution(source.ModelID) == "" && rule.Unit != pricing.Tiered {
		return preparedActivation{}, err
	}
	// Publish the priced offering without inventing a protocol or bounds for a
	// source that has no executable adapter. Existing adapters remain usable.
	const ruleText = "按实际账单结算"
	maximum := "0.000000" // presentation only; no quote/dispatch contract
	if rule.Unit == pricing.Token || rule.Unit == pricing.Tiered {
		maximum = ""
	}
	endpoint := c.Capability
	if endpoint == "text" {
		endpoint = "chat"
	}
	prepared = preparedActivation{
		OfferingConnectivityTarget: OfferingConnectivityTarget{
			Activation: Activation{Capability: c.Capability, Endpoint: endpoint, CredentialScope: c.Scope, UpstreamModel: c.UpstreamModel,
				MaxPoints: maximum, Constraints: []byte(`{"publication_only":true}`), Catalog: source.Specification, RuleJSON: c.RuleJSON, PriceSource: source,
				Price: pricing.Version{ID: c.PriceID, OfferingID: c.OfferingID, Number: c.PriceNumber, Rule: rule}},
			SourceSnapshotID: c.SnapshotID,
		},
		params: []byte(`{}`), publicRule: ruleText,
	}
	return prepared, nil
}

func (c activationCandidate) prepareExecution(source PriceSource, rule pricing.Rule) (preparedActivation, error) {
	return c.prepareExecutionForTemplate(source, rule, false)
}

func (c activationCandidate) prepareExecutionForTemplate(source PriceSource, rule pricing.Rule, configuredVideo bool) (preparedActivation, error) {
	endpoint, constraints, params, publicRule, maximum, err := activationConfigurationForTemplate(c.Capability, c.Scope, source, rule, configuredVideo)
	if err != nil {
		var spec aicostModelSpec
		if json.Unmarshal(source.Specification, &spec) == nil {
			if reason := activationSupportIssue(spec, rule.Unit); reason != "" {
				return preparedActivation{}, &ActivationBlocker{Reason: reason}
			}
		}
		return preparedActivation{}, err
	}
	wire := connectivityWire(endpoint, constraints)
	if wire == "" || !validIdentifier(c.PublicID, 160) || !validPublicCopy(c.Name, c.Description, publicRule) || !safeReviewedParameters(params) {
		return preparedActivation{}, ErrActivationConfiguration
	}
	a := Activation{Capability: c.Capability, Endpoint: endpoint, CredentialScope: c.Scope, UpstreamModel: c.UpstreamModel,
		MaxPoints: maximum, Constraints: constraints, Catalog: source.Specification, RuleJSON: c.RuleJSON, PriceSource: source,
		Price: pricing.Version{ID: c.PriceID, OfferingID: c.OfferingID, Number: c.PriceNumber, Rule: rule}}
	validation := ValidationContract{Capability: c.Capability}
	if c.Capability != "video_generation" || VideoUpscaleResolution(source.ModelID) == "" {
		// Bounds validation expects a non-empty contract ID. The candidate has no
		// activation ID yet; don't expose the temporary validation ID to callers.
		validationInput := a
		validationInput.ID = c.PriceID
		validation, err = activationValidationContract(validationInput)
		if err != nil {
			return preparedActivation{}, ErrActivationConfiguration
		}
		if c.Capability == "video_generation" {
			count := validation.Parameters["count"]
			if count.Maximum > 0 && (count.Maximum < videoduration.MinimumSeconds || count.Minimum > videoduration.MaximumSeconds) {
				return preparedActivation{}, &ActivationBlocker{Reason: "该型号已保存的时长与平台支持的 5–15 秒视频协议不兼容"}
			}
		}
	}
	return preparedActivation{OfferingConnectivityTarget{a, validation, c.SnapshotID, wire}, params, publicRule}, nil
}

// Same default wire as generation's textWire(TextOpenAI), where an empty
// internal wire name is normalized to openai_chat for evidence.
func connectivityWire(endpoint string, raw []byte) string {
	var contract struct {
		TextWire  string   `json:"text_wire_protocol"`
		TextWires []string `json:"text_wire_protocols"`
		ImageWire string   `json:"image_wire_protocol"`
	}
	if json.Unmarshal(raw, &contract) != nil {
		return ""
	}
	switch endpoint {
	case "chat":
		for _, wire := range [...]string{"openai_chat", "anthropic_messages", "openai_responses", "gemini_generate_content"} {
			if wire == contract.TextWire || slices.Contains(contract.TextWires, wire) {
				return wire
			}
		}
	case "image_generation", "image_edit":
		if contract.ImageWire == "" {
			return "openai_images"
		}
		if contract.ImageWire == "gemini_generate_content" {
			return contract.ImageWire
		}
	case "video_generation":
		return "openai_videos"
	}
	return ""
}

func loadActivationCandidate(ctx context.Context, tx pgx.Tx, offeringID string) (activationCandidate, error) {
	var c activationCandidate
	// The selected price is locked and the source receipt is immutable.
	query := `SELECT o.id::text,o.capability,p.id::text,o.upstream_snapshot_id::text,COALESCE(o.channel_scope,s.source_scope),o.upstream_model_id,
		o.display_name,COALESCE(o.public_description,''),o.id::text,p.billing_unit,p.version_no,
		p.pricing_rule,p.upstream_reference,COALESCE((` + strings.Replace(activationPriceProjection, "$1", "clock_timestamp()", 1) + `),false)
		FROM public.model_offerings o
		JOIN public.price_versions p ON p.id=(SELECT id FROM public.price_versions WHERE offering_id=o.id AND version_no IS NOT NULL ORDER BY version_no DESC LIMIT 1)
		JOIN public.model_source_receipts s ON s.id=o.upstream_snapshot_id
		WHERE o.id=$1 FOR SHARE OF p`
	err := tx.QueryRow(ctx, query, offeringID).Scan(&c.OfferingID, &c.Capability, &c.PriceID, &c.SnapshotID,
		&c.Scope, &c.UpstreamModel, &c.Name, &c.Description, &c.PublicID, &c.Unit, &c.PriceNumber, &c.RuleJSON, &c.SourceJSON, &c.PriceMatches)
	if errors.Is(err, pgx.ErrNoRows) {
		return c, ErrOfferingUnavailable
	}
	return c, err
}
