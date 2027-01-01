package models

import (
	"encoding/json"
	"errors"
	"sort"
	"time"

	"ai-drama-studio-server/internal/pricing"
)

// Pricing is an explicitly approved public POINTS tariff, not an upstream cost.
// Rule is a human-reviewed, nonempty public description of the billing formula;
// executable pricing and upper-bound estimation need separate model adapters.
type Pricing struct {
	VersionID          string     `json:"version_id"`
	Unit               string     `json:"unit"` // token, request, image, second, tiered
	PublicRule         string     `json:"public_rule"`
	MaxPoints          string     `json:"max_points"` // decimal string with at most six places
	EffectiveAt        time.Time  `json:"-"`
	RetiredAt          *time.Time `json:"-"`
	ConversionVerified bool       `json:"-"`
	UpperBoundVerified bool       `json:"-"`
	PublicCopyReviewed bool       `json:"-"`
}

// TestEvidence refers to a real upstream request and reconciled usage record.
// Merely setting a test_status flag cannot qualify an offering for publication.
type TestEvidence struct {
	UpstreamRequestID string
	CredentialScope   string
	UpstreamModelID   string
	Endpoint          string
	UsageReconciled   bool
	ResultVerified    bool
	TestedAt          time.Time
}

type Capability struct {
	Kind             string
	Endpoint         string
	PublicParameters map[string]any // derived from reviewed adapter, never upstream raw JSON
	AdapterReviewed  bool
	ContractPassed   bool // true only for real, approved per-model/endpoint tests
	TestedAt         time.Time
}

type Offering struct {
	ID                 string
	PublicModelID      string
	DisplayName        string
	Description        string
	Status             string
	SourceSnapshotID   string
	SourceReviewed     bool // changes in source pricing/parameters require new review
	PublicCopyReviewed bool // display text and parameter descriptions reviewed for sensitive data
	UpstreamVisible    bool // checked against the same credential's /v1/models
	Capabilities       []Capability
	Pricing            Pricing
	PublishedAt        time.Time
	Evidence           []TestEvidence
	// Internal values must never be added to the PublicModel projection.
	UpstreamModelID string
	CredentialScope string
}

// PublicationFailures is a fail-closed gate. Only an approved model with an
// explicitly verified unit, test evidence, and bounded quote may be published.
func PublicationFailures(m Offering, now time.Time) []string {
	var reasons []string
	if !validIdentifier(m.PublicModelID, 160) || !validIdentifier(m.UpstreamModelID, 200) || !validIdentifier(m.ID, 160) || !validPublicCopy(m.DisplayName, m.Description, m.Pricing.PublicRule) {
		reasons = append(reasons, "model_identity")
	}
	if m.SourceSnapshotID == "" || !m.SourceReviewed || !m.PublicCopyReviewed || !m.UpstreamVisible {
		reasons = append(reasons, "source_review")
	}
	if len(m.Capabilities) == 0 {
		reasons = append(reasons, "capability_missing")
	}
	for _, c := range m.Capabilities {
		_, parametersErr := clonePublicParameters(c.PublicParameters)
		if !validCapability(c.Kind) || c.Endpoint == "" || !c.AdapterReviewed || !c.ContractPassed || c.TestedAt.IsZero() || parametersErr != nil || !hasEvidence(m, c) {
			reasons = append(reasons, "capability_untested")
			break
		}
	}
	if m.Pricing.VersionID == "" || !validBillingUnit(m.Pricing.Unit) || m.Pricing.PublicRule == "" || !m.Pricing.PublicCopyReviewed || !m.Pricing.ConversionVerified || !m.Pricing.UpperBoundVerified || !validPoints(m.Pricing.MaxPoints) || m.Pricing.EffectiveAt.IsZero() || now.Before(m.Pricing.EffectiveAt) || (m.Pricing.RetiredAt != nil && !now.Before(*m.Pricing.RetiredAt)) {
		reasons = append(reasons, "price_unverified")
	}
	return reasons
}

func hasEvidence(m Offering, c Capability) bool {
	for _, e := range m.Evidence {
		if e.UpstreamRequestID != "" && e.CredentialScope == m.CredentialScope && e.UpstreamModelID == m.UpstreamModelID && e.Endpoint == c.Endpoint && e.UsageReconciled && e.ResultVerified && !e.TestedAt.IsZero() && !e.TestedAt.Before(c.TestedAt) {
			return true
		}
	}
	return false
}

func validCapability(s string) bool {
	switch s {
	case "text", "image_generation", "image_edit", "video_generation":
		return true
	}
	return false
}
func validBillingUnit(s string) bool {
	switch s {
	case "token", "request", "image", "second", "tiered":
		return true
	}
	return false
}
func validPoints(s string) bool {
	if s == "" {
		return false
	}
	dot := false
	fraction := 0
	for _, r := range s {
		if r == '.' && !dot {
			dot = true
			continue
		}
		if r < '0' || r > '9' {
			return false
		}
		if dot {
			fraction++
		}
	}
	whole := len(s)
	if dot {
		whole -= fraction + 1
	}
	return s[0] != '.' && s[len(s)-1] != '.' && fraction <= 6 && whole <= 14
}

type PublicModel struct {
	ParameterPairs    []pricing.ParameterPairRule `json:"parameter_pairs,omitempty"`
	MaxOutputTokens   uint64                      `json:"max_output_tokens,omitempty"`
	ID                string                      `json:"id"`
	OfferingID        string                      `json:"offering_id"`
	Name              string                      `json:"name"`
	Description       string                      `json:"description,omitempty"`
	Icon              string                      `json:"icon,omitempty"`
	Capability        string                      `json:"capability"`
	FlexibleVideo     bool                        `json:"flexible_video,omitempty"`
	Callable          *bool                       `json:"callable,omitempty"` // User directory only; never bypasses request admission.
	UnavailableReason string                      `json:"unavailable_reason,omitempty"`
	Modes             []string                    `json:"modes"`
	Parameters        map[string]any              `json:"parameters"`
	Price             PublicPrice                 `json:"price"`
	API               []APICapability             `json:"api"`
	PublishedAt       time.Time                   `json:"-"`
	MetricsModelID    string                      `json:"-"` // Internal lookup key, never a public calling name.
}

// PublicModes describes the request shapes, independently of billing units.
func PublicModes(capability string, videoReferenceImage bool) []string {
	switch capability {
	case "text":
		return []string{"text"}
	case "image_generation":
		return []string{"text_to_image"}
	case "image_edit":
		return []string{"image_to_image"}
	case "video_generation":
		if videoReferenceImage {
			return []string{"text_to_video", "image_to_video"}
		}
		return []string{"text_to_video"}
	default:
		return []string{}
	}
}

type PublicPrice struct {
	Unit           string                     `json:"unit"`
	Rule           string                     `json:"rule"`
	Provisional    bool                       `json:"provisional,omitempty"`
	MaxPoints      string                     `json:"max_points,omitempty"`
	StartingPoints string                     `json:"starting_points,omitempty"` // Display only; uses Unit.
	MinPrice       string                     `json:"min_price,omitempty"`       // Public unit rate, not a reservation.
	MaxPrice       string                     `json:"max_price,omitempty"`       // Public unit rate, not a reservation.
	TieredEstimate *PublicTieredPriceEstimate `json:"tiered_estimate,omitempty"`
}

// PublicTieredPriceEstimate is a display-only reference for a specified
// short-context request mix, not a quote or billing input.
type PublicTieredPriceEstimate struct {
	Points                 string `json:"points"`
	InputTokensPerRequest  uint64 `json:"input_tokens_per_request"`
	OutputTokensPerRequest uint64 `json:"output_tokens_per_request"`
	Requests               uint64 `json:"requests"`
}

// TieredPublicRule describes ledger pricing without exposing upstream terms.
const TieredPublicRule = "按实际用量结算；暂无法提供价格预估"

func publicPriceProjection(unit, rule, maxPoints string) PublicPrice {
	if unit == "tiered" {
		return PublicPrice{Unit: unit, Rule: TieredPublicRule}
	}
	if hasSupplierCopy(rule) {
		rule = TieredPublicRule
	}
	return PublicPrice{Unit: unit, Rule: rule, MaxPoints: maxPoints}
}

// PublicList takes authorization results from the caller. An empty whitelist
// for a Key means NO grants; session callers set keyID to empty. It never
// includes upstream IDs, raw catalog data, group prices or credential scopes.
func PublicList(all []Offering, keyID string, allowedOfferingIDs map[string]bool, now time.Time) []PublicModel {
	result := make([]PublicModel, 0)
	for _, m := range all {
		if m.Status != "published" || m.PublishedAt.IsZero() || now.Before(m.PublishedAt) || len(PublicationFailures(m, now)) != 0 {
			continue
		}
		if keyID != "" && !allowedOfferingIDs[m.ID] {
			continue
		}
		name, description := publicCatalogCopy(m.DisplayName, m.Description)
		for _, c := range m.Capabilities {
			// JSON round-trip detaches nested maps and forbids unexpected Go types;
			// public parameters must be independently reviewed and non-sensitive.
			params, err := clonePublicParameters(c.PublicParameters)
			if err != nil {
				continue
			}
			result = append(result, PublicModel{ID: m.PublicModelID, OfferingID: m.ID, Name: name,
				Description: description, Capability: c.Kind, Modes: PublicModes(c.Kind, false), Parameters: publicCatalogParameters(params),
				Price: publicPriceProjection(m.Pricing.Unit, m.Pricing.PublicRule, m.Pricing.MaxPoints), PublishedAt: m.PublishedAt,
				API: apiCapabilities(c.Kind, nil)})
		}
	}
	sort.Slice(result, func(i, j int) bool {
		if result[i].ID == result[j].ID {
			return result[i].Capability < result[j].Capability
		}
		return result[i].ID < result[j].ID
	})
	return result
}

var ErrNoPublicParameters = errors.New("invalid public model parameters")

func clonePublicParameters(v map[string]any) (map[string]any, error) {
	if len(v) == 0 || containsCredential(v) {
		return nil, ErrNoPublicParameters
	}
	b, err := json.Marshal(v)
	if err != nil || len(b) > 64<<10 {
		return nil, ErrNoPublicParameters
	}
	var clone map[string]any
	if err = json.Unmarshal(b, &clone); err != nil || !safePublicParameters(clone) {
		return nil, ErrNoPublicParameters
	}
	return clone, nil
}
