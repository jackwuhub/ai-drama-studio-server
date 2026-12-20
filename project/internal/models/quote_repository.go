package models

import (
	"context"
	"encoding/json"
	"errors"
	"time"

	"ai-drama-studio-server/internal/pricing"
	"github.com/jackc/pgx/v5"
)

const quoteLifetime = 5 * time.Minute

const quoteAvailabilityQuery = `SELECT to_regclass('public.quote_usage_evidence') IS NOT NULL
    AND to_regclass('public.model_publication_reviews') IS NOT NULL
    AND (SELECT count(*) FROM public.schema_migrations WHERE version IN (3,4)) = 2`

const quoteModelQuery = `SELECT o.id::text, o.public_model_id, o.display_name,
    COALESCE(o.public_description,''), o.capability, r.reviewed_public_parameters,
    p.billing_unit, r.public_price_rule->>'rule', r.max_points::text,
    r.id::text, r.reviewed_constraints, p.id::text, p.version_no,
    p.effective_at, p.retired_at, p.pricing_rule` + publicModelEligibility + `
    AND o.public_model_id=$2`

// ValidationContract describes the current allowed input for a validation run.
type ValidationContract struct {
	ParameterPairs      []pricing.ParameterPairRule
	Capability          string
	Parameters          map[string]pricing.ParameterSpec
	VideoReferenceImage bool
	MaxOutputTokens     uint64
}

func ReadValidationContract(ctx context.Context, tx pgx.Tx, modelID string, now time.Time) (ValidationContract, error) {
	var result ValidationContract
	var raw []byte
	if !validIdentifier(modelID, 160) {
		return result, ErrCatalogInput
	}
	if err := checkQuoteAvailability(ctx, tx); err != nil {
		return result, err
	}
	var offeringID string
	err := tx.QueryRow(ctx, `SELECT id::text FROM public.model_offerings WHERE public_model_id=$1 AND status='published' FOR SHARE`, modelID).Scan(&offeringID)
	if errors.Is(err, pgx.ErrNoRows) {
		return result, ErrReviewUnavailable
	}
	if err != nil {
		return result, ErrCatalogStorage
	}
	activation, err := ReadActivation(ctx, tx, modelID, now)
	if err == nil {
		if activation.Price.OfferingID != offeringID {
			return result, ErrReviewUnavailable
		}
		return activationValidationContract(activation)
	}
	if !errors.Is(err, ErrReviewUnavailable) {
		return result, err
	}
	err = tx.QueryRow(ctx, `SELECT o.capability,r.reviewed_constraints`+publicModelEligibility+`
		AND o.id=$2 FOR SHARE OF p,c,t`, now, offeringID).Scan(&result.Capability, &raw)
	if errors.Is(err, pgx.ErrNoRows) {
		return result, ErrReviewUnavailable
	}
	if err != nil {
		return result, ErrCatalogStorage
	}
	if result.Capability == "text" {
		maximum, err := textMaximumUsage(raw)
		if err != nil {
			return result, ErrReviewUnavailable
		}
		result.MaxOutputTokens = maximum.Output
		return result, nil
	}
	var video struct {
		ReferenceImage bool `json:"video_reference_image"`
	}
	if json.Unmarshal(raw, &video) != nil {
		return result, ErrReviewUnavailable
	}
	contract, _, _, err := readReviewedQuoteModel(ctx, tx, quoteModelQuery, modelID, now)
	if err != nil {
		return result, err
	}
	result.Parameters = contract.AllowedParameters
	result.VideoReferenceImage = video.ReferenceImage
	return result, nil
}

func activationValidationContract(activation Activation) (ValidationContract, error) {
	if activation.Capability == "text" {
		var limits struct {
			MaxOutputTokens uint64 `json:"activation_max_output_tokens"`
		}
		unit := activation.Price.Rule.Unit
		if activation.Endpoint != "chat" || (unit != pricing.Token && unit != pricing.Request && unit != pricing.Tiered) ||
			json.Unmarshal(activation.Constraints, &limits) != nil || limits.MaxOutputTokens == 0 {
			return ValidationContract{}, ErrReviewUnavailable
		}
		return ValidationContract{Capability: activation.Capability, MaxOutputTokens: limits.MaxOutputTokens}, nil
	}
	contract, err := activationQuoteContract(activation)
	if err != nil {
		return ValidationContract{}, err
	}
	return ValidationContract{Capability: activation.Capability, Parameters: contract.AllowedParameters, ParameterPairs: contract.ParameterPairs,
		VideoReferenceImage: contract.VideoReferenceImage}, nil
}

// ReadReservationQuoteModel reads the current public quote contract while the
// caller holds a lock on the offering. Lock its executable eligibility records
// against changes through the remainder of the reservation transaction.
func ReadReservationQuoteModel(ctx context.Context, tx pgx.Tx, modelID string, now time.Time) (pricing.Contract, pricing.Version, []byte, error) {
	return readQuoteModelWithQuery(ctx, tx, quoteModelQuery+` FOR SHARE OF p,c,t`, modelID, now)
}

// ReadTextPrice locks the current reviewed text price for generation admission.
func ReadTextPrice(ctx context.Context, tx pgx.Tx, modelID string, now time.Time) (pricing.Version, string, error) {
	var version pricing.Version
	var rule []byte
	var scope string
	err := tx.QueryRow(ctx, `SELECT p.id::text,o.id::text,p.pricing_rule,r.credential_scope`+publicModelEligibility+`
		AND o.public_model_id=$2 AND o.capability='text'
		AND (p.billing_unit='token' OR (p.billing_unit='request' AND p.upstream_reference->>'price_multiplier' <> ''))
		FOR SHARE OF p,c,t`, now, modelID).
		Scan(&version.ID, &version.OfferingID, &rule, &scope)
	if errors.Is(err, pgx.ErrNoRows) {
		return version, "", ErrReviewUnavailable
	}
	if err != nil {
		return version, "", err
	}
	if strictJSON(rule, &version.Rule) != nil || (version.Rule.Unit != pricing.Token && version.Rule.Unit != pricing.Request) {
		return version, "", pricing.ErrRule
	}
	_, err = pricing.Calculate(version.Rule, pricing.Usage{})
	return version, scope, err
}

// CheckQuoteAvailability verifies that the reviewed quote writer's schema is installed.
func CheckQuoteAvailability(ctx context.Context, tx pgx.Tx) error {
	return checkQuoteAvailability(ctx, tx)
}

type ModelQuote struct {
	ID           string    `json:"id"`
	ModelID      string    `json:"model_id"`
	QuotedPoints string    `json:"quoted_points"`
	MaxPoints    string    `json:"max_points"`
	ExpiresAt    time.Time `json:"expires_at"`
}

func (s PublicStore) QuoteParameters(ctx context.Context, modelID string) (map[string]pricing.ParameterSpec, error) {
	contract, err := s.QuoteOptions(ctx, modelID)
	return contract.AllowedParameters, err
}

// QuoteOptions reads parameters and execution affordances from one contract.
func (s PublicStore) QuoteOptions(ctx context.Context, modelID string) (pricing.Contract, error) {
	if !s.Available() {
		return pricing.Contract{}, ErrReviewUnavailable
	}
	if err := checkQuoteAvailability(ctx, s.repo.db); err != nil {
		return pricing.Contract{}, err
	}
	contract, _, _, err := readQuoteModel(ctx, s.repo.db, modelID, time.Now().UTC())
	return contract, err
}

func (s PublicStore) CreateQuote(ctx context.Context, userID, modelID string, parameters json.RawMessage) (ModelQuote, error) {
	return s.CreateActorQuote(ctx, userID, "", modelID, parameters)
}

func (s PublicStore) CreateActorQuote(ctx context.Context, userID, keyID, modelID string, parameters json.RawMessage) (ModelQuote, error) {
	var result ModelQuote
	db, ok := s.repo.db.(interface {
		Begin(context.Context) (pgx.Tx, error)
	})
	if !ok {
		return result, ErrReviewUnavailable
	}
	if !validCatalogUUID(userID) || (keyID != "" && !validCatalogUUID(keyID)) || !validIdentifier(modelID, 160) {
		return result, ErrCatalogInput
	}
	tx, err := db.Begin(ctx)
	if err != nil {
		return result, ErrCatalogStorage
	}
	defer tx.Rollback(ctx)
	if err = checkQuoteAvailability(ctx, tx); err != nil {
		return result, err
	}
	var offeringID string
	if err = tx.QueryRow(ctx, `SELECT id::text FROM public.model_offerings
		WHERE public_model_id=$1 AND status='published' FOR SHARE`, modelID).Scan(&offeringID); err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return result, ErrReviewUnavailable
		}
		return result, ErrCatalogStorage
	}
	var now time.Time
	if err = tx.QueryRow(ctx, `SELECT clock_timestamp()`).Scan(&now); err != nil {
		return result, ErrCatalogStorage
	}
	result, err = CreateReviewedQuoteTx(ctx, tx, userID, keyID, offeringID, modelID, parameters, now)
	if err != nil {
		return ModelQuote{}, err
	}
	if err = tx.Commit(ctx); err != nil {
		return ModelQuote{}, ErrCatalogStorage
	}
	return result, nil
}

// CreateReviewedQuoteTx writes a bounded quote and its contract evidence.
// The caller checks quote availability and locks the published offering first.
func CreateReviewedQuoteTx(ctx context.Context, tx pgx.Tx, userID, keyID, offeringID, modelID string, parameters json.RawMessage, now time.Time) (ModelQuote, error) {
	var result ModelQuote
	contract, version, rule, err := ReadReservationQuoteModel(ctx, tx, modelID, now)
	if err != nil {
		return result, err
	}
	if version.OfferingID != offeringID {
		return result, ErrReviewUnavailable
	}
	expires := now.Add(quoteLifetime)
	if !version.RetiredAt.IsZero() && version.RetiredAt.Before(expires) {
		expires = version.RetiredAt
	}
	quote, fingerprint, err := pricing.NewBoundedQuote(contract, version, parameters, now, expires)
	if err != nil {
		return result, ErrCatalogInput
	}
	id, err := catalogUUID()
	if err != nil {
		return result, ErrCatalogStorage
	}
	result = ModelQuote{id, modelID, quote.QuotedPoints.String(), quote.MaxPoints.String(), quote.ExpiresAt}
	if contract.CurrentConfiguration {
		_, err = tx.Exec(ctx, `INSERT INTO public.quotes
			(id,user_id,offering_id,validated_parameters,quoted_points,max_points,expires_at,evidence_eligible,api_key_id,model_quote_snapshot)
			VALUES ($1,$2,$3,$4,$5::text::numeric,$6::text::numeric,$7,true,NULLIF($8,'')::uuid,
			   jsonb_build_object('config_token',$9::text,'pricing_rule',$10::jsonb,'parameters_fingerprint',$11::text,
			                      'expected_usage',$12::jsonb,'maximum_usage',$13::jsonb))`,
			id, userID, offeringID, parameters, result.QuotedPoints, result.MaxPoints, result.ExpiresAt, keyID,
			contract.ID, rule, fingerprint, quoteUsage(quote.Expected), quoteUsage(quote.Maximum))
		if err != nil {
			return ModelQuote{}, ErrCatalogStorage
		}
		return result, nil
	}
	_, err = tx.Exec(ctx, `INSERT INTO public.quotes
		(id,user_id,offering_id,price_version_id,validated_parameters,quoted_points,max_points,expires_at,evidence_eligible,created_at,api_key_id)
		VALUES ($1,$2,$3,$4,$5,$6::text::numeric,$7::text::numeric,$8,true,$9,NULLIF($10,'')::uuid)`,
		id, userID, version.OfferingID, version.ID, parameters, result.QuotedPoints, result.MaxPoints, result.ExpiresAt, now, keyID)
	if err != nil {
		return ModelQuote{}, ErrCatalogStorage
	}
	if contract.Configured {
		_, err = tx.Exec(ctx, `INSERT INTO public.quote_usage_evidence
			(quote_id,verification_status,expected_usage,maximum_usage,usage_source,source_reference,parameters_fingerprint,
			validated_parameters_snapshot,offering_id,price_version_id,publication_review_id,activation_id,reviewed_pricing_rule)
			VALUES ($1,'verified',$2,$3,'activation_contract',$4,$5,$6,$7,$8,NULL,$9,$10)`,
			id, quoteUsage(quote.Expected), quoteUsage(quote.Maximum), "model-activation:"+contract.ID,
			fingerprint, parameters, version.OfferingID, version.ID, contract.ID, rule)
	} else {
		_, err = tx.Exec(ctx, `INSERT INTO public.quote_usage_evidence
			(quote_id,verification_status,expected_usage,maximum_usage,usage_source,source_reference,parameters_fingerprint,
			validated_parameters_snapshot,offering_id,price_version_id,publication_review_id,reviewed_pricing_rule)
			VALUES ($1,'verified',$2,$3,'reviewed_contract',$4,$5,$6,$7,$8,$9,$10)`,
			id, quoteUsage(quote.Expected), quoteUsage(quote.Maximum), "publication-review:"+contract.ID,
			fingerprint, parameters, version.OfferingID, version.ID, contract.ID, rule)
	}
	if err != nil {
		return ModelQuote{}, ErrCatalogStorage
	}
	return result, nil
}

type quoteReader interface {
	QueryRow(context.Context, string, ...any) pgx.Row
}

func checkQuoteAvailability(ctx context.Context, db quoteReader) error {
	var available bool
	if err := db.QueryRow(ctx, quoteAvailabilityQuery).Scan(&available); err != nil {
		return ErrCatalogStorage
	}
	if !available {
		return ErrReviewUnavailable
	}
	return nil
}

func readQuoteModel(ctx context.Context, db quoteReader, modelID string, now time.Time) (pricing.Contract, pricing.Version, []byte, error) {
	return readQuoteModelWithQuery(ctx, db, quoteModelQuery, modelID, now)
}

func readQuoteModelWithQuery(ctx context.Context, db quoteReader, query, modelID string, now time.Time) (pricing.Contract, pricing.Version, []byte, error) {
	if !validIdentifier(modelID, 160) {
		return pricing.Contract{}, pricing.Version{}, nil, ErrReviewUnavailable
	}
	activation, err := ReadActivation(ctx, db, modelID, now)
	if err == nil {
		contract, err := activationQuoteContract(activation)
		if err != nil {
			return pricing.Contract{}, pricing.Version{}, nil, err
		}
		return contract, activation.Price, activation.RuleJSON, nil
	}
	if !errors.Is(err, ErrReviewUnavailable) {
		return pricing.Contract{}, pricing.Version{}, nil, err
	}
	return readReviewedQuoteModel(ctx, db, query, modelID, now)
}

func activationQuoteContract(activation Activation) (pricing.Contract, error) {
	switch activation.Capability {
	case "image_generation", "image_edit", "video_generation":
	default:
		return pricing.Contract{}, ErrReviewUnavailable
	}
	contract, err := parseQuoteContract(activation.Constraints, activation.ID, activation.Price.Rule.Unit, activation.MaxPoints)
	if err != nil {
		return pricing.Contract{}, err
	}
	contract.Configured = true
	contract.CurrentConfiguration = activation.CurrentConfiguration
	contract.VideoReferenceImage = activation.Capability == "video_generation" && reviewedVideoReference(activation.Constraints)
	if validateQuoteContract(contract, activation.Price) != nil {
		return pricing.Contract{}, ErrReviewUnavailable
	}
	return contract, nil
}

func readReviewedQuoteModel(ctx context.Context, db quoteReader, query, modelID string, now time.Time) (pricing.Contract, pricing.Version, []byte, error) {
	var row publicModelRow
	var contract pricing.Contract
	var version pricing.Version
	var reviewID string
	var constraints, rule []byte
	var retiredAt *time.Time
	err := db.QueryRow(ctx, query, now, modelID).Scan(&row.offeringID, &row.modelID, &row.name, &row.description,
		&row.capability, &row.rawParameters, &row.unit, &row.rule, &row.maxPoints,
		&reviewID, &constraints, &version.ID, &version.Number, &version.EffectiveAt, &retiredAt, &rule)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return contract, version, nil, ErrReviewUnavailable
		}
		return contract, version, nil, ErrCatalogStorage
	}
	_, public := reviewedPublicModel(row.offeringID, row.modelID, row.name, row.description, row.capability,
		row.rawParameters, row.unit, row.rule, row.maxPoints)
	if !public || strictJSON(rule, &version.Rule) != nil {
		return contract, version, nil, ErrReviewUnavailable
	}
	version.OfferingID = row.offeringID
	if retiredAt != nil {
		version.RetiredAt = *retiredAt
	}
	contract, err = loadQuoteContract(constraints, reviewID, pricing.Unit(row.unit), row.maxPoints)
	if err != nil || validateQuoteContract(contract, version) != nil {
		return pricing.Contract{}, pricing.Version{}, nil, ErrReviewUnavailable
	}
	contract.VideoReferenceImage = row.capability == "video_generation" && reviewedVideoReference(constraints)
	return contract, version, rule, nil
}

func reviewedVideoReference(constraints []byte) bool {
	var feature struct {
		Reference json.RawMessage `json:"video_reference_image"`
	}
	return json.Unmarshal(constraints, &feature) == nil && string(feature.Reference) == "true"
}

func loadQuoteContract(constraints []byte, id string, unit pricing.Unit, maxPoints string) (pricing.Contract, error) {
	contract, err := parseQuoteContract(constraints, id, unit, maxPoints)
	if err == nil {
		contract.Reviewed = true
		contract.TestPassed = true
	}
	return contract, err
}

func parseQuoteContract(constraints []byte, id string, unit pricing.Unit, maxPoints string) (pricing.Contract, error) {
	var input struct {
		QuoteContract json.RawMessage `json:"quote_contract"`
	}
	var q struct {
		FixedMaximum    uint64                           `json:"fixed_maximum"`
		PlatformMaximum uint64                           `json:"platform_maximum"`
		RequestSeconds  bool                             `json:"request_seconds,omitempty"`
		Parameters      map[string]pricing.ParameterSpec `json:"parameters"`
		ParameterPairs  []pricing.ParameterPairRule      `json:"parameter_pairs,omitempty"`
	}
	if len(constraints) > 64<<10 || json.Unmarshal(constraints, &input) != nil || strictJSON(input.QuoteContract, &q) != nil {
		return pricing.Contract{}, ErrReviewUnavailable
	}
	for name, spec := range q.Parameters {
		if !validPublicText(name, 256, true) || containsInternalPublicField(map[string]any{name: nil}) || spec.Maximum > 9007199254740991 {
			return pricing.Contract{}, ErrReviewUnavailable
		}
		for _, value := range spec.Values {
			if !validPublicText(value, 256, true) {
				return pricing.Contract{}, ErrReviewUnavailable
			}
		}
	}
	if len(q.ParameterPairs) > 8 {
		return pricing.Contract{}, ErrReviewUnavailable
	}
	for _, pair := range q.ParameterPairs {
		if !pair.Valid(q.Parameters) {
			return pricing.Contract{}, ErrReviewUnavailable
		}
	}
	return pricing.Contract{ID: id, Unit: unit,
		AllowedParameters: q.Parameters, FixedMaximum: q.FixedMaximum, PlatformMaximum: q.PlatformMaximum, ReviewMaxPoints: maxPoints, RequestSeconds: q.RequestSeconds, ParameterPairs: q.ParameterPairs}, nil
}

func validateQuoteContract(contract pricing.Contract, version pricing.Version) error {
	parameters := make(map[string]any, len(contract.AllowedParameters))
	for name, spec := range contract.AllowedParameters {
		if len(spec.Numbers) > 0 {
			parameters[name] = spec.Numbers[0]
		} else if spec.Maximum > 0 {
			n := max(1, spec.Minimum)
			if spec.Minimum == 0 && spec.Step > 1 {
				n = spec.Step
			}
			parameters[name] = n
		} else if len(spec.Values) > 0 {
			parameters[name] = spec.Values[0]
		}
	}
	// Every published pair rule is locally valid. A bounded search verifies
	// at least one globally valid purchase, including overlapping rules.
	var search func(int) bool
	steps := 0
	search = func(i int) bool {
		steps++
		if steps > 4096 {
			return false
		}
		if i == len(contract.ParameterPairs) {
			raw, e := json.Marshal(parameters)
			if e != nil {
				return false
			}
			_, e = pricing.DeriveBounds(contract, version, raw)
			return e == nil
		}
		rule := contract.ParameterPairs[i]
		oldL, oldR := parameters[rule.Fields[0]], parameters[rule.Fields[1]]
		defer func() { parameters[rule.Fields[0]], parameters[rule.Fields[1]] = oldL, oldR }()
		for _, pair := range rule.Pairs {
			left, right, ok := rule.Values(contract.AllowedParameters, pair)
			if !ok {
				return false
			}
			parameters[rule.Fields[0]], parameters[rule.Fields[1]] = left, right
			if search(i + 1) {
				return true
			}
		}
		return false
	}
	if len(contract.ParameterPairs) > 0 {
		if search(0) {
			return nil
		}
		return pricing.ErrBounds
	}
	raw, err := json.Marshal(parameters)
	if err != nil {
		return err
	}
	_, err = pricing.DeriveBounds(contract, version, raw)
	return err
}

func quoteUsage(usage pricing.Usage) map[string]uint64 {
	return map[string]uint64{
		"requests": usage.Requests, "images": usage.Images, "seconds": usage.Seconds,
		"uncached_input": usage.UncachedInput, "output": usage.Output,
		"cache_read": usage.CacheRead, "cache_write": usage.CacheWrite,
	}
}
