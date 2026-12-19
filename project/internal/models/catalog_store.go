package models

import (
	"context"
	"crypto/rand"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"ai-drama-studio-server/internal/pricing"
	"ai-drama-studio-server/internal/videoduration"
	"github.com/jackc/pgx/v5/pgxpool"
)

var (
	ErrCatalogInput         = errors.New("invalid catalog store input")
	ErrCatalogForbidden     = errors.New("operator authorization required")
	ErrCatalogNotFound      = errors.New("catalog resource not found")
	ErrCatalogSnapshotStale = errors.New("newer catalog snapshot already stored")
	ErrPriceDraftConflict   = errors.New("price draft is not editable or version changed")
	ErrPriceGroupConflict   = errors.New("price draft group differs from the fixed upstream model group")
	ErrPriceBillingConflict = errors.New("price draft changes established billing conversion inputs")
	ErrCatalogStorage       = errors.New("catalog storage failed")
)

// CatalogStore manages AICost snapshots and offerings on internal operator paths.
type CatalogStore struct {
	repository       catalogRepository
	priceMultiplier  string
	pointsPerUSD     string
	quotaPerUSD      uint64
	cnyPerUSD        string
	verifyVisibility func(context.Context, string, string) error
}

// WithAICostVisibility checks new operator writes against the real model list
// for the exact credential scope. Runtime dispatch and settlement stay offline.
func (s CatalogStore) WithAICostVisibility(verify func(context.Context, string, string) error) CatalogStore {
	s.verifyVisibility = verify
	return s
}

func (s CatalogStore) WithAICostBillingDefaults(points string, quota uint64, cny string) CatalogStore {
	s.pointsPerUSD, s.quotaPerUSD, s.cnyPerUSD = points, quota, cny
	return s
}

func (s CatalogStore) aicostPointsPerUnit() string {
	if s.cnyPerUSD != "" {
		return s.cnyPerUSD
	}
	if s.pointsPerUSD != "" {
		return s.pointsPerUSD
	}
	return "1"
}

func (s CatalogStore) WithAICostPriceMultiplier(multiplier string) CatalogStore {
	s.priceMultiplier = multiplier
	return s
}

func NewCatalogStore(pool *pgxpool.Pool) CatalogStore {
	if pool == nil {
		return CatalogStore{}
	}
	return CatalogStore{repository: pgCatalogRepository{pool: pool}}
}

func (s CatalogStore) Available() bool { return s.hasCatalogRepository() }

type CatalogSummary struct {
	ID             string    `json:"id"`
	CatalogVersion string    `json:"catalog_version"`
	SourceScope    string    `json:"source_scope"`
	SHA256         string    `json:"sha256"`
	ModelCount     int       `json:"model_count"`
	FetchedAt      time.Time `json:"fetched_at"`
}

// SaveSnapshot revalidates even a caller-constructed Snapshot. The full upstream
// envelope, including unknown fields, is stored as private jsonb. An identical
// observation returns the current snapshot ID for that scope. Primary changes
// to existing offerings are recorded in the same transaction as the snapshot.
func (s CatalogStore) SaveSnapshot(ctx context.Context, snapshot Snapshot) (string, error) {
	if !s.hasCatalogRepository() {
		return "", ErrCatalogInput
	}
	verified, err := ImportAICostSnapshot(snapshot.Payload, snapshot.SourceScope, snapshot.FetchedAt)
	if err != nil || snapshot.CatalogVersion != verified.CatalogVersion || snapshot.SHA256 != verified.SHA256 {
		return "", ErrCatalogInput
	}
	id, err := catalogUUID()
	if err != nil {
		return "", ErrCatalogStorage
	}
	storedID, err := s.catalogRepository().insertSnapshot(ctx, id, verified)
	if errors.Is(err, ErrCatalogSnapshotStale) {
		return "", err
	}
	if err != nil {
		return "", ErrCatalogStorage
	}
	return storedID, nil
}

// ListOperatorSummaries requires a caller-authenticated operator ID, then
// verifies its active database record. Never route this method to a user/Key.
// Limit is bounded to prevent unbounded reads; unknown fields and prices never
// appear in this projection.
func (s CatalogStore) ListOperatorSummaries(ctx context.Context, operatorID string, limit int) ([]CatalogSummary, error) {
	if !s.hasCatalogRepository() || !validCatalogUUID(operatorID) || limit < 1 || limit > 100 {
		return nil, ErrCatalogInput
	}
	if err := s.authorizeOperator(ctx, operatorID); err != nil {
		return nil, err
	}
	results, err := s.catalogRepository().listOperatorSummaries(ctx, limit)
	if err != nil {
		return nil, ErrCatalogStorage
	}
	return results, nil
}

// OperatorPayload is an explicit, separately authorized raw-payload retrieval
// for internal audits only. Never return its result through a public catalog API.
func (s CatalogStore) OperatorPayload(ctx context.Context, operatorID, snapshotID string) (json.RawMessage, error) {
	if !s.hasCatalogRepository() || !validCatalogUUID(operatorID) || !validCatalogUUID(snapshotID) {
		return nil, ErrCatalogInput
	}
	if err := s.authorizeOperator(ctx, operatorID); err != nil {
		return nil, err
	}
	payload, err := s.catalogRepository().operatorPayload(ctx, snapshotID)
	if errors.Is(err, errCatalogSnapshotMissing) {
		return nil, ErrCatalogNotFound
	}
	if err != nil {
		return nil, ErrCatalogStorage
	}
	return json.RawMessage(payload), nil
}

func (s CatalogStore) OperatorCatalogChanges(ctx context.Context, operatorID string) (CatalogChanges, error) {
	if !s.hasCatalogRepository() || !validCatalogUUID(operatorID) {
		return CatalogChanges{}, ErrCatalogInput
	}
	if err := s.authorizeOperator(ctx, operatorID); err != nil {
		return CatalogChanges{}, err
	}
	changes, err := s.catalogRepository().catalogChanges(ctx)
	if err != nil {
		return CatalogChanges{}, ErrCatalogStorage
	}
	quota := s.quotaPerUSD
	if quota == 0 {
		quota = aicostPreviewQuotaPerUSD
	}
	for i := range changes.Changes {
		change := &changes.Changes[i]
		change.BeforePricing = catalogChangePricing(change.beforeSpec, quota)
		change.AfterPricing = catalogChangePricing(change.afterSpec, quota)
		if change.Kind == "added" && !equalCatalogJSON(change.afterSpec, change.currentSpec) {
			change.CurrentPricing = catalogChangePricing(change.currentSpec, quota)
		}
	}
	return changes, nil
}

func catalogChangePricing(raw json.RawMessage, quota uint64) *CatalogChangePricing {
	var model aicostModelSpec
	if len(raw) == 0 || json.Unmarshal(raw, &model) != nil || model.ID == "" {
		return nil
	}
	channels, _ := aicostChannelPrices(raw, model.EnabledGroups, quota)
	unit := model.billingUnit()
	if unit == pricing.Tiered && len(channels) == 0 {
		unit = ""
	}
	return &CatalogChangePricing{BillingUnit: unit, ChannelPrices: channels}
}

func (s CatalogStore) AcknowledgeOperatorCatalogChange(ctx context.Context, operatorID, id string) error {
	if !s.hasCatalogRepository() || !validCatalogUUID(operatorID) || !validCatalogUUID(id) {
		return ErrCatalogInput
	}
	if err := s.authorizeOperator(ctx, operatorID); err != nil {
		return err
	}
	err := s.catalogRepository().acknowledgeCatalogChange(ctx, operatorID, id)
	if err == nil || errors.Is(err, ErrCatalogNotFound) {
		return err
	}
	return ErrCatalogStorage
}

func (s CatalogStore) OperatorModelGroups(ctx context.Context, operatorID, snapshotID string) (AICostModelGroups, error) {
	data, err := s.operatorCatalogData(ctx, operatorID, snapshotID)
	if err != nil {
		return AICostModelGroups{}, err
	}
	quota := s.quotaPerUSD
	if quota == 0 {
		quota = aicostPreviewQuotaPerUSD
	}
	points := s.aicostPointsPerUnit()
	groups := groupAICostModelsWithBilling(snapshotID, data, quota, points)
	markup, err := s.currentMarkup(ctx)
	if err != nil {
		return AICostModelGroups{}, err
	}
	groups.DefaultPriceMultiplier = markup.Multiplier
	groups.DefaultMarkupPercent = markup.Percent
	groups.CNYPerUSD = points // legacy JSON field name; RMB per AiCost billing unit
	return groups, nil
}

func (s CatalogStore) operatorCatalogData(ctx context.Context, operatorID, snapshotID string) (aicostCatalogData, error) {
	payload, err := s.OperatorPayload(ctx, operatorID, snapshotID)
	if err != nil {
		return aicostCatalogData{}, err
	}
	return decodeAICostCatalogData(payload)
}

type PriceDraftInput struct {
	MediaInputTransport string         `json:"media_input_transport,omitempty"`
	SnapshotID          string         `json:"snapshot_id"`
	ModelID             string         `json:"model_id"`
	Group               string         `json:"group"`
	DisplayName         string         `json:"display_name"`
	Capability          string         `json:"capability"`
	ExpectedVersion     int            `json:"expected_version"`
	Rule                pricing.Rule   `json:"pricing_rule"`
	AICostBilling       *AICostBilling `json:"aicost_billing,omitempty"`
	MarkupPercent       *string        `json:"markup_percent,omitempty"`
	LedgerOnly          bool           `json:"ledger_only,omitempty"`
	TextWireProtocol    string         `json:"text_wire_protocol,omitempty"`
}

type PriceSource struct {
	MediaInputTransport string          `json:"media_input_transport,omitempty"`
	Provider            string          `json:"provider"`
	SnapshotID          string          `json:"snapshot_id"`
	CatalogVersion      string          `json:"catalog_version"`
	ModelID             string          `json:"model_id"`
	Group               string          `json:"group"`
	Specification       json.RawMessage `json:"upstream_spec"`
	AICostBilling       *AICostBilling  `json:"aicost_billing,omitempty"`
	PriceMultiplier     string          `json:"price_multiplier,omitempty"`
	LedgerOnly          bool            `json:"ledger_only,omitempty"`
	TextWireProtocol    string          `json:"text_wire_protocol,omitempty"`
	VideoDurationPolicy string          `json:"video_duration_policy,omitempty"`
}

type PriceDraft struct {
	OfferingID    string       `json:"offering_id"`
	PublicModelID string       `json:"public_model_id"`
	DisplayName   string       `json:"display_name"`
	Capability    string       `json:"capability"`
	VersionID     string       `json:"price_version_id"`
	Version       int          `json:"version"`
	Rule          pricing.Rule `json:"pricing_rule"`
	Source        PriceSource  `json:"upstream_reference"`
	CreatedAt     time.Time    `json:"created_at"`
}

func (s CatalogStore) SaveOperatorPriceDraft(ctx context.Context, operatorID, publicModelID string, input PriceDraftInput) (PriceDraft, error) {
	if !s.Available() || (input.ExpectedVersion == 0 && (publicModelID != input.ModelID || input.TextWireProtocol != "")) {
		return PriceDraft{}, ErrCatalogInput
	}
	if input.MarkupPercent == nil && input.AICostBilling == nil && input.Group == "" && input.Rule == (pricing.Rule{}) {
		if err := s.authorizeOperator(ctx, operatorID); err != nil {
			return PriceDraft{}, err
		}
		markup, err := s.currentMarkup(ctx)
		if err != nil {
			return PriceDraft{}, err
		}
		input.MarkupPercent = &markup.Percent
	}
	if input.MediaInputTransport != "" && input.MediaInputTransport != "multipart" && input.MediaInputTransport != "url" {
		return PriceDraft{}, ErrCatalogInput
	}
	uniform := input.MarkupPercent != nil
	if input.TextWireProtocol != "" && (!uniform || input.Capability != "text") {
		return PriceDraft{}, ErrCatalogInput
	}
	if input.LedgerOnly && (!uniform || input.Capability != "text") {
		return PriceDraft{}, ErrCatalogInput
	}
	multiplier := s.priceMultiplier
	var previous PriceDraft
	if uniform {
		if aicostMarkupFactor(*input.MarkupPercent) == nil || input.AICostBilling != nil || input.Group != "" || input.Rule != (pricing.Rule{}) {
			return PriceDraft{}, ErrCatalogInput
		}
		if multiplier == "" {
			multiplier = "1"
		}
		// The legacy field name is kept for compatibility with frozen versions.
		billing := AICostBilling{MarkupPercent: aicostUSDDecimal(aicostCatalogDecimal(*input.MarkupPercent)), PointsPerUSD: s.aicostPointsPerUnit(), QuotaPerUSD: s.quotaPerUSD}
		if input.ExpectedVersion > 0 {
			var err error
			previous, err = s.OperatorPriceDraft(ctx, operatorID, publicModelID)
			if err != nil {
				if errors.Is(err, ErrCatalogNotFound) {
					return PriceDraft{}, ErrPriceDraftConflict
				}
				return PriceDraft{}, err
			}
			if previous.Source.AICostBilling != nil {
				billing.QuotaPerUSD = previous.Source.AICostBilling.QuotaPerUSD
			}
		}
		input.AICostBilling = &billing
	}
	lowest := multiplier != ""
	if lowest && input.AICostBilling == nil {
		return PriceDraft{}, ErrCatalogInput
	}
	canonical := lowest || (input.AICostBilling != nil && len(input.AICostBilling.ChannelMarkups) > 0)
	requestedImageEdit := canonical && input.ExpectedVersion == 0 && input.Capability == "image_edit"
	switch input.TextWireProtocol {
	case "openai_responses", "gemini_generate_content", "":
	default:
		return PriceDraft{}, ErrCatalogInput
	}
	if !validIdentifier(publicModelID, 160) || !validIdentifier(input.ModelID, 200) ||
		input.ExpectedVersion < 0 {
		return PriceDraft{}, ErrCatalogInput
	}
	if input.AICostBilling == nil {
		if _, err := pricing.Calculate(input.Rule, pricing.Usage{}); err != nil {
			return PriceDraft{}, ErrCatalogInput
		}
	} else {
		if input.Rule != (pricing.Rule{}) || (input.Group != "" && input.Group != input.AICostBilling.Group) ||
			(!lowest && len(input.AICostBilling.ChannelMarkups) > 1) {
			return PriceDraft{}, ErrCatalogInput
		}
		input.Group = input.AICostBilling.Group
	}
	data, err := s.operatorCatalogData(ctx, operatorID, input.SnapshotID)
	if err != nil {
		return PriceDraft{}, err
	}
	for _, raw := range data.Models {
		var spec aicostModelSpec
		decodeErr := json.Unmarshal(raw, &spec)
		if spec.ID != input.ModelID {
			continue
		}
		if decodeErr != nil {
			return PriceDraft{}, ErrCatalogInput
		}
		if input.TextWireProtocol != "" && !spec.supportsNativeTextWire(input.TextWireProtocol) {
			return PriceDraft{}, ErrCatalogInput
		}
		if input.Capability == "text" && (spec.verifiedImageWire() || spec.verifiedVideoWire()) {
			return PriceDraft{}, ErrCatalogInput
		}
		if input.AICostBilling != nil {
			if lowest {
				billing := *input.AICostBilling
				if input.LedgerOnly {
					if _, _, estimateErr := billing.lowestPricingRule(raw, multiplier); estimateErr == nil {
						return PriceDraft{}, ErrCatalogInput
					}
					input.Rule, input.Group, err = billing.ledgerOnlyPricingRule(raw, multiplier)
				} else {
					input.Rule, input.Group, err = billing.lowestPricingRule(raw, multiplier)
				}
				billing.Group = input.Group
				input.AICostBilling = &billing
			} else {
				input.Rule, err = input.AICostBilling.pricingRule(raw)
			}
			if err != nil {
				return PriceDraft{}, ErrCatalogInput
			}
		}
		if requestedImageEdit {
			if _, _, _, err := imageConfiguration(spec, "image_edit"); err != nil {
				return PriceDraft{}, ErrCatalogInput
			}
		} else if canonical && input.TextWireProtocol == "" {
			input.Capability = spec.capability()
			if (input.Capability == "image_generation" || input.Capability == "image_edit") && input.ExpectedVersion > 0 {
				// Keep the capability of an existing draft even if tags changed.
				current := previous
				var err error
				if !uniform {
					current, err = s.catalogRepository().priceDraft(ctx, publicModelID)
				}
				if err != nil && !errors.Is(err, ErrCatalogNotFound) {
					return PriceDraft{}, ErrCatalogStorage
				}
				if err == nil && (current.Capability == "image_generation" || current.Capability == "image_edit") {
					input.Capability = current.Capability
				}
			}
		}
		if input.ExpectedVersion == 0 && ((spec.catalogType() == "image" && input.Capability == "text") ||
			(spec.catalogType() == "video" && input.Capability == "text")) {
			return PriceDraft{}, ErrCatalogInput
		}
		input.DisplayName = spec.ID
		if !validPublicText(input.DisplayName, 160, true) || (!input.LedgerOnly && !spec.allowsDraft(input.Capability, input.Group, input.Rule.Unit)) ||
			(input.LedgerOnly && input.Capability != "text") {
			return PriceDraft{}, ErrCatalogInput
		}
		source := PriceSource{Provider: "aicost", SnapshotID: strings.ToLower(input.SnapshotID),
			CatalogVersion: data.CatalogVersion, ModelID: spec.ID, Group: input.Group, Specification: raw,
			AICostBilling: input.AICostBilling, PriceMultiplier: multiplier, LedgerOnly: input.LedgerOnly, TextWireProtocol: input.TextWireProtocol}
		source.MediaInputTransport = input.MediaInputTransport
		if source.MediaInputTransport == "" && previous.Source.MediaInputTransport != "" {
			source.MediaInputTransport = previous.Source.MediaInputTransport
		}
		if source.MediaInputTransport != "" && input.Capability != "video_generation" && input.Capability != "image_edit" {
			return PriceDraft{}, ErrCatalogInput
		}
		if input.Capability == "video_generation" {
			// Policy changes must produce a new immutable price/activation version.
			source.VideoDurationPolicy = videoduration.PolicyVersion
		}
		// A markup-only edit can retain existing upstream evidence. A changed
		// model specification still uses the newly selected catalog snapshot.
		if uniform && previous.Source.Provider == source.Provider && previous.Source.ModelID == source.ModelID &&
			validCatalogUUID(previous.Source.SnapshotID) && !strings.EqualFold(previous.Source.SnapshotID, source.SnapshotID) &&
			equalCatalogJSON(previous.Source.Specification, source.Specification) {
			old, err := s.repository.operatorPayload(ctx, previous.Source.SnapshotID)
			if err != nil {
				return PriceDraft{}, ErrCatalogStorage
			}
			oldCatalog, err := decodeAICostSnapshotModels(old)
			if err != nil {
				return PriceDraft{}, ErrCatalogStorage
			}
			if equalCatalogJSON(oldCatalog.Models[source.ModelID], source.Specification) {
				source.SnapshotID = previous.Source.SnapshotID
				source.CatalogVersion = previous.Source.CatalogVersion
			}
		}
		if input.ExpectedVersion == 0 && s.verifyVisibility != nil {
			scope, err := s.catalogRepository().snapshotScope(ctx, source.SnapshotID)
			if err != nil {
				return PriceDraft{}, ErrCatalogStorage
			}
			if err := s.verifyVisibility(ctx, scope, source.ModelID); err != nil {
				return PriceDraft{}, err
			}
		}
		draft, err := s.catalogRepository().savePriceDraft(ctx, operatorID, publicModelID, input, source)
		if err != nil && !errors.Is(err, ErrPriceDraftConflict) && !errors.Is(err, ErrPriceGroupConflict) && !errors.Is(err, ErrPriceBillingConflict) && !errors.Is(err, ErrCatalogSnapshotStale) {
			return PriceDraft{}, ErrCatalogStorage
		}
		return draft, err
	}
	return PriceDraft{}, ErrCatalogNotFound
}

func (s CatalogStore) OperatorPriceDraft(ctx context.Context, operatorID, publicModelID string) (PriceDraft, error) {
	if !s.hasCatalogRepository() || !validCatalogUUID(operatorID) || !validIdentifier(publicModelID, 160) {
		return PriceDraft{}, ErrCatalogInput
	}
	if err := s.authorizeOperator(ctx, operatorID); err != nil {
		return PriceDraft{}, err
	}
	draft, err := s.catalogRepository().priceDraft(ctx, publicModelID)
	if err != nil && !errors.Is(err, ErrCatalogNotFound) {
		return PriceDraft{}, ErrCatalogStorage
	}
	return draft, err
}

type OperatorOffering struct {
	SourceSnapshotID       string          `json:"source_snapshot_id"`
	OfferingID             string          `json:"offering_id"`
	PublicID               string          `json:"public_model_id"`
	ModelID                string          `json:"model_id"`
	Name                   string          `json:"display_name"`
	Capability             string          `json:"capability"`
	Status                 string          `json:"status"`
	ListedOnly             bool            `json:"listed_only,omitempty"`
	Available              bool            `json:"available"`
	Version                int             `json:"version"`
	Rule                   json.RawMessage `json:"pricing_rule,omitempty"`
	Group                  string          `json:"group,omitempty"`
	FixedGroup             string          `json:"fixed_group,omitempty"`
	ExecutionGroup         string          `json:"execution_group,omitempty"`
	PriceMultiplier        string          `json:"price_multiplier,omitempty"`
	LedgerOnly             bool            `json:"ledger_only,omitempty"`
	TextWireProtocol       string          `json:"text_wire_protocol,omitempty"`
	API                    []APICapability `json:"api,omitempty"`
	AICostBilling          *AICostBilling  `json:"aicost_billing,omitempty"`
	TestPassed             int             `json:"test_passed"`
	TestTotal              int             `json:"test_total"`
	UserInvocationVerified bool            `json:"user_invocation_verified"`
}

var ErrOfferingUnavailable = errors.New("offering is retired or lacks an active saved price")

func (s CatalogStore) ListOperatorOfferings(ctx context.Context, operatorID string, now time.Time) ([]OperatorOffering, error) {
	if !s.Available() || !validCatalogUUID(operatorID) || now.IsZero() {
		return nil, ErrCatalogInput
	}
	if err := s.authorizeOperator(ctx, operatorID); err != nil {
		return nil, err
	}
	items, err := s.repository.listOfferings(ctx, now)
	if err != nil {
		return nil, ErrCatalogStorage
	}
	return items, nil
}

// SetOperatorOfferingEnabled atomically publishes a priced activation or withdraws it.
func (s CatalogStore) SetOperatorOfferingEnabled(ctx context.Context, operatorID, offeringID string, enabled bool) error {
	if !s.Available() || !validCatalogUUID(operatorID) || !validCatalogUUID(offeringID) {
		return ErrCatalogInput
	}
	if err := s.authorizeOperator(ctx, operatorID); err != nil {
		return err
	}
	err := s.repository.setOfferingEnabled(ctx, operatorID, offeringID, enabled, s.verifyVisibility)
	if err != nil && !errors.Is(err, ErrCatalogNotFound) && !errors.Is(err, ErrOfferingUnavailable) &&
		!errors.Is(err, ErrActivationMigrationRequired) && !errors.Is(err, ErrActivationConfiguration) {
		var check *catalogVisibilityError
		if errors.As(err, &check) {
			return check.err
		}
		return ErrCatalogStorage
	}
	return err
}

type catalogVisibilityError struct{ err error }

func (e *catalogVisibilityError) Error() string { return "upstream model visibility check failed" }

func (s CatalogStore) authorizeOperator(ctx context.Context, operatorID string) error {
	return s.catalogRepository().authorizeOperator(ctx, operatorID)
}

func (s CatalogStore) catalogRepository() catalogRepository { return s.repository }

func (s CatalogStore) hasCatalogRepository() bool { return s.repository != nil }

func catalogUUID() (string, error) {
	var b [16]byte
	if _, err := rand.Read(b[:]); err != nil {
		return "", err
	}
	b[6] = b[6]&0x0f | 0x40
	b[8] = b[8]&0x3f | 0x80
	return fmt.Sprintf("%x-%x-%x-%x-%x", b[:4], b[4:6], b[6:8], b[8:10], b[10:]), nil
}

func validCatalogUUID(s string) bool {
	if len(s) != 36 {
		return false
	}
	for i, c := range s {
		if i == 8 || i == 13 || i == 18 || i == 23 {
			if c != '-' {
				return false
			}
			continue
		}
		if !((c >= '0' && c <= '9') || (c >= 'a' && c <= 'f') || (c >= 'A' && c <= 'F')) {
			return false
		}
	}
	return true
}
