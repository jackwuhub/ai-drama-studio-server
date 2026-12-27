package models

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"maps"
	"math/big"
	"slices"
	"time"

	"ai-drama-studio-server/internal/pricing"
	"github.com/jackc/pgx/v5"
)

const quoteLifetime = 5 * time.Minute

const quoteAvailabilityQuery = `SELECT to_regclass('public.quote_usage_evidence') IS NOT NULL
    AND to_regclass('public.model_publication_reviews') IS NOT NULL
    AND (SELECT count(*) FROM public.schema_migrations WHERE version IN (3,4)) = 2`

const quoteModelColumns = `SELECT o.id::text, public.offering_legacy_model_key(o.id), o.display_name,
    COALESCE(o.public_description,''), o.capability, r.reviewed_public_parameters,
    p.billing_unit, r.public_price_rule->>'rule', r.max_points::text,
    r.id::text, r.reviewed_constraints, p.id::text, p.version_no,
    p.effective_at, p.retired_at, p.pricing_rule` + publicModelEligibility
const quoteModelQuery = quoteModelColumns + legacyPublicModelIDFilter

// ValidationContract describes the current allowed input for a validation run.
type ValidationContract struct {
	ParameterPairs      []pricing.ParameterPairRule
	Capability          string
	Parameters          map[string]pricing.ParameterSpec
	VideoReferenceImage bool
	MaxOutputTokens     uint64
	UnlimitedTextOutput bool
}

func ReadValidationContract(ctx context.Context, tx pgx.Tx, modelID string, now time.Time) (ValidationContract, error) {
	return readValidationContract(ctx, tx, modelID, now, false)
}

func ReadValidationContractByOffering(ctx context.Context, tx pgx.Tx, offeringID string, now time.Time) (ValidationContract, error) {
	return readValidationContract(ctx, tx, offeringID, now, true)
}

func readValidationContract(ctx context.Context, tx pgx.Tx, modelID string, now time.Time, byOffering bool) (ValidationContract, error) {
	var result ValidationContract
	var raw []byte
	if !validIdentifier(modelID, 160) || byOffering && !validCatalogUUID(modelID) {
		return result, ErrCatalogInput
	}
	if err := checkQuoteAvailability(ctx, tx); err != nil {
		return result, err
	}
	var offeringID string
	predicate := `id=public.offering_id_for_legacy_model_key($1)`
	if byOffering {
		predicate = `id=$1::uuid`
	}
	err := tx.QueryRow(ctx, `SELECT id::text FROM public.model_offerings WHERE `+predicate+` AND status='published' FOR SHARE`, modelID).Scan(&offeringID)
	if errors.Is(err, pgx.ErrNoRows) {
		return result, ErrReviewUnavailable
	}
	if err != nil {
		return result, ErrCatalogStorage
	}
	readActivation := ReadActivation
	if byOffering {
		readActivation = ReadActivationByOffering
	}
	activation, err := readActivation(ctx, tx, modelID, now)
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
	var contract pricing.Contract
	if byOffering {
		contract, _, _, err = ReadReservationQuoteModelByOffering(ctx, tx, offeringID, now)
	} else {
		contract, _, _, err = readReviewedQuoteModel(ctx, tx, quoteModelQuery, modelID, now)
	}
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
			MaxOutputTokens   uint64 `json:"activation_max_output_tokens"`
			Unlimited         bool   `json:"xiaoxiao_unlimited_text_output"`
			PlatformUnlimited bool   `json:"platform_text_unlimited_output"`
		}
		unit := activation.Price.Rule.Unit
		if activation.Endpoint != "chat" || (unit != pricing.Token && unit != pricing.Request && unit != pricing.Tiered) ||
			json.Unmarshal(activation.Constraints, &limits) != nil || limits.MaxOutputTokens == 0 && !limits.Unlimited && !limits.PlatformUnlimited {
			return ValidationContract{}, ErrReviewUnavailable
		}
		return ValidationContract{Capability: activation.Capability, MaxOutputTokens: limits.MaxOutputTokens, UnlimitedTextOutput: limits.Unlimited || limits.PlatformUnlimited}, nil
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

func ReadReservationQuoteModelByOffering(ctx context.Context, tx pgx.Tx, offeringID string, now time.Time) (pricing.Contract, pricing.Version, []byte, error) {
	return readQuoteModelForIdentity(ctx, tx, quoteModelColumns+publicOfferingIDFilter+` FOR SHARE OF p,c,t`, offeringID, now, true)
}

// ReadTextPrice locks the current reviewed text price for generation admission.
func ReadTextPrice(ctx context.Context, tx pgx.Tx, modelID string, now time.Time) (pricing.Version, string, error) {
	return readTextPrice(ctx, tx, legacyPublicModelIDFilter, modelID, now)
}

func ReadTextPriceByOffering(ctx context.Context, tx pgx.Tx, offeringID string, now time.Time) (pricing.Version, string, error) {
	if !validCatalogUUID(offeringID) {
		return pricing.Version{}, "", ErrReviewUnavailable
	}
	return readTextPrice(ctx, tx, publicOfferingIDFilter, offeringID, now)
}

func readTextPrice(ctx context.Context, tx pgx.Tx, predicate, modelID string, now time.Time) (pricing.Version, string, error) {
	var version pricing.Version
	var rule []byte
	var scope string
	err := tx.QueryRow(ctx, `SELECT p.id::text,o.id::text,p.pricing_rule,r.credential_scope`+publicModelEligibility+predicate+`
		AND o.capability='text'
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
	ID                     string    `json:"id"`
	ModelID                string    `json:"model_id"`
	QuotedPoints           string    `json:"quoted_points"`
	MaxPoints              string    `json:"max_points,omitempty"`
	Provisional            bool      `json:"provisional,omitempty"`
	ReservePoints          string    `json:"reserve_points,omitempty"`
	CatalogEstimatedPoints string    `json:"catalog_estimated_points,omitempty"`
	ExpiresAt              time.Time `json:"expires_at"`
}

func (s PublicStore) QuoteParameters(ctx context.Context, modelID string) (map[string]pricing.ParameterSpec, error) {
	contract, err := s.QuoteOptions(ctx, modelID)
	return contract.AllowedParameters, err
}

// QuoteOptions reads parameters and execution affordances from one contract.
func (s PublicStore) QuoteOptions(ctx context.Context, modelID string) (pricing.Contract, error) {
	return s.QuoteOptionsForAcceptedModel(ctx, AcceptedModel{LegacyID: modelID})
}

func (s PublicStore) QuoteOptionsForAcceptedModel(ctx context.Context, model AcceptedModel) (pricing.Contract, error) {
	if !s.Available() {
		return pricing.Contract{}, ErrReviewUnavailable
	}
	if err := checkQuoteAvailability(ctx, s.repo.db); err != nil {
		return pricing.Contract{}, err
	}
	if model.OfferingID != "" {
		contract, _, _, err := readQuoteModelForIdentity(ctx, s.repo.db, quoteModelColumns+publicOfferingIDFilter, model.OfferingID, time.Now().UTC(), true)
		return contract, err
	}
	contract, _, _, err := readQuoteModel(ctx, s.repo.db, model.LegacyID, time.Now().UTC())
	return contract, err
}

// PublicQuoteOptionsForAcceptedModel exposes video duration under its wire name.
// The pricing contract itself retains its historical count dimension.
func (s PublicStore) PublicQuoteOptionsForAcceptedModel(ctx context.Context, model AcceptedModel) (pricing.Contract, error) {
	contract, err := s.QuoteOptionsForAcceptedModel(ctx, model)
	if err != nil {
		return pricing.Contract{}, err
	}
	var capability string
	err = s.repo.db.QueryRow(ctx, `SELECT capability FROM public.model_offerings
		WHERE id=COALESCE(NULLIF($1,'')::uuid, public.offering_id_for_legacy_model_key($2))`, model.OfferingID, model.LegacyID).Scan(&capability)
	if err != nil {
		return pricing.Contract{}, ErrCatalogStorage
	}
	if capability == "video_generation" {
		contract = publicVideoQuoteContract(contract)
		var public PublicModel
		if model.OfferingID != "" {
			public, err = s.FindPublicByOffering(ctx, "", nil, time.Now().UTC(), model.OfferingID)
		} else {
			public, err = s.FindPublic(ctx, "", nil, time.Now().UTC(), model.LegacyID)
		}
		if err != nil {
			return pricing.Contract{}, err
		}
		// Some contracts have an internal optional seconds bound without
		// exposing a duration setting in the published model.
		if public.Parameters["seconds"] == nil && public.Parameters["duration"] == nil {
			delete(contract.AllowedParameters, "seconds")
			pairs := contract.ParameterPairs[:0]
			for _, pair := range contract.ParameterPairs {
				if pair.Fields[0] != "seconds" && pair.Fields[1] != "seconds" {
					pairs = append(pairs, pair)
				}
			}
			contract.ParameterPairs = pairs
		}
	}
	return contract, nil
}

func publicVideoQuoteContract(contract pricing.Contract) pricing.Contract {
	parameters := make(map[string]pricing.ParameterSpec, len(contract.AllowedParameters))
	for name, spec := range contract.AllowedParameters {
		if name == "count" {
			name = "seconds"
		}
		parameters[name] = spec
	}
	contract.AllowedParameters = parameters
	contract.ParameterPairs = append([]pricing.ParameterPairRule(nil), contract.ParameterPairs...)
	for i := range contract.ParameterPairs {
		for j, name := range contract.ParameterPairs[i].Fields {
			if name == "count" {
				contract.ParameterPairs[i].Fields[j] = "seconds"
			}
		}
	}
	return contract
}

func videoQuoteParameters(raw json.RawMessage) (json.RawMessage, error) {
	dec := json.NewDecoder(bytes.NewReader(raw))
	start, err := dec.Token()
	if err != nil || start != json.Delim('{') {
		return nil, ErrCatalogInput
	}
	fields := make(map[string]json.RawMessage)
	for dec.More() {
		key, err := dec.Token()
		name, ok := key.(string)
		if err != nil || !ok {
			return nil, ErrCatalogInput
		}
		if fields[name] != nil {
			return nil, &pricing.ParameterError{Field: "parameters", Message: "请求包含重复字段"}
		}
		var value json.RawMessage
		if dec.Decode(&value) != nil {
			return nil, ErrCatalogInput
		}
		fields[name] = value
	}
	if strictJSON(raw, new(map[string]json.RawMessage)) != nil {
		return nil, ErrCatalogInput
	}
	if fields["count"] != nil {
		return nil, &pricing.ParameterError{Field: "count", Message: "视频报价请使用 seconds 或 duration"}
	}
	if fields["seconds"] != nil && fields["duration"] != nil {
		return nil, &pricing.ParameterError{Field: "seconds", Message: "seconds 与 duration 只能传一个"}
	}
	for _, name := range []string{"seconds", "duration"} {
		if value := fields[name]; value != nil {
			fields["count"] = value
			delete(fields, name)
		}
	}
	encoded, err := json.Marshal(fields)
	if err != nil {
		return nil, ErrCatalogInput
	}
	return encoded, nil
}

func (s PublicStore) CreateQuote(ctx context.Context, userID, modelID string, parameters json.RawMessage) (ModelQuote, error) {
	return s.CreateActorQuote(ctx, userID, "", modelID, parameters)
}

func (s PublicStore) CreateActorQuote(ctx context.Context, userID, keyID, modelID string, parameters json.RawMessage) (ModelQuote, error) {
	return s.CreateActorQuoteForAcceptedModel(ctx, userID, keyID, AcceptedModel{LegacyID: modelID}, parameters)
}

func (s PublicStore) CreateActorQuoteForAcceptedModel(ctx context.Context, userID, keyID string, model AcceptedModel, parameters json.RawMessage) (ModelQuote, error) {
	var result ModelQuote
	db, ok := s.repo.db.(interface {
		Begin(context.Context) (pgx.Tx, error)
	})
	if !ok {
		return result, ErrReviewUnavailable
	}
	if !validCatalogUUID(userID) || (keyID != "" && !validCatalogUUID(keyID)) || !validIdentifier(model.LegacyID, 160) ||
		(model.OfferingID != "" && !validCatalogUUID(model.OfferingID)) || (model.OfferingID == "" && model.CallName != "") {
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
	offeringID := model.OfferingID
	var locked string
	if offeringID == "" {
		err = tx.QueryRow(ctx, `SELECT id::text FROM public.model_offerings
			WHERE id=public.offering_id_for_legacy_model_key($1) AND status='published' FOR SHARE`, model.LegacyID).Scan(&offeringID)
	} else {
		err = tx.QueryRow(ctx, `SELECT id::text FROM public.model_offerings
			WHERE id=($1::text)::uuid AND status='published' FOR SHARE`, offeringID).Scan(&locked)
		if err == nil && model.CallName != "" {
			err = tx.QueryRow(ctx, `SELECT call_name FROM public.model_public_call_names
				WHERE call_name=$1 AND offering_id=($2::text)::uuid FOR SHARE`, model.CallName, offeringID).Scan(&locked)
		}
	}
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return result, ErrReviewUnavailable
		}
		return result, ErrCatalogStorage
	}
	var now time.Time
	var capability string
	if err = tx.QueryRow(ctx, `SELECT clock_timestamp(), capability FROM public.model_offerings WHERE id=($1::text)::uuid`, offeringID).Scan(&now, &capability); err != nil {
		return result, ErrCatalogStorage
	}
	if capability == "video_generation" {
		parameters, err = videoQuoteParameters(parameters)
		if err != nil {
			return result, err
		}
	}
	if model.OfferingID == "" {
		result, err = CreateReviewedQuoteTx(ctx, tx, userID, keyID, offeringID, model.LegacyID, parameters, now)
	} else {
		result, err = CreateReviewedQuoteByOfferingTx(ctx, tx, userID, keyID, offeringID, parameters, now)
	}
	if err != nil {
		var problem *pricing.ParameterError
		if capability == "video_generation" && errors.As(err, &problem) {
			copy := *problem
			if copy.Field == "count" {
				copy.Field = "seconds"
			}
			copy.Fields = append([]string(nil), problem.Fields...)
			for i, field := range copy.Fields {
				if field == "count" {
					copy.Fields[i] = "seconds"
				}
			}
			return ModelQuote{}, &copy
		}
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
	contract, version, rule, err := ReadReservationQuoteModel(ctx, tx, modelID, now)
	if err != nil {
		return ModelQuote{}, err
	}
	return writeReviewedQuote(ctx, tx, userID, keyID, offeringID, modelID, parameters, now, contract, version, rule)
}

func CreateReviewedQuoteByOfferingTx(ctx context.Context, tx pgx.Tx, userID, keyID, offeringID string, parameters json.RawMessage, now time.Time) (ModelQuote, error) {
	contract, version, rule, err := ReadReservationQuoteModelByOffering(ctx, tx, offeringID, now)
	if err != nil {
		return ModelQuote{}, err
	}
	return writeReviewedQuote(ctx, tx, userID, keyID, offeringID, "", parameters, now, contract, version, rule)
}

func writeReviewedQuote(ctx context.Context, tx pgx.Tx, userID, keyID, offeringID, modelID string, parameters json.RawMessage, now time.Time, contract pricing.Contract, version pricing.Version, rule []byte) (ModelQuote, error) {
	var result ModelQuote
	if version.OfferingID != offeringID {
		return result, ErrReviewUnavailable
	}
	expires := now.Add(quoteLifetime)
	if !version.RetiredAt.IsZero() && version.RetiredAt.Before(expires) {
		expires = version.RetiredAt
	}
	quote, fingerprint, err := pricing.NewBoundedQuote(contract, version, parameters, now, expires)
	if err != nil {
		var problem *pricing.ParameterError
		if errors.As(err, &problem) {
			return result, problem
		}
		return result, ErrCatalogInput
	}
	id, err := catalogUUID()
	if err != nil {
		return result, ErrCatalogStorage
	}
	result = ModelQuote{ID: id, ModelID: modelID, QuotedPoints: quote.QuotedPoints.String(), MaxPoints: quote.MaxPoints.String(), ExpiresAt: quote.ExpiresAt}
	reserve, err := pricing.MediaReservation(contract, version, parameters, quote.Expected, quote.Maximum)
	if err != nil {
		return ModelQuote{}, ErrReviewUnavailable
	}
	result.ReservePoints = reserve.String()
	if contract.StatementOnly {
		// Persist the verified ceiling in storage for quote integrity only. The
		// caller receives the estimate and intended hold, never a settlement cap.
		result.Provisional, result.MaxPoints = true, ""
		result.CatalogEstimatedPoints = xiaoxiaoQuoteCatalogEstimate(contract, parameters, quote.Expected.Seconds)
	}
	if contract.CurrentConfiguration {
		priceID := version.ID
		if priceID == contract.ID {
			priceID = "" // A snapshot-only configuration predates a proven price link.
		}
		_, err = tx.Exec(ctx, `INSERT INTO public.quotes
			(id,user_id,offering_id,validated_parameters,quoted_points,max_points,expires_at,evidence_eligible,api_key_id,price_version_id,model_quote_snapshot)
			VALUES ($1,$2,$3,$4,$5::text::numeric,$6::text::numeric,$7,true,NULLIF($8,'')::uuid,
			   NULLIF($14,'')::uuid,
			   jsonb_build_object('config_token',$9::text,'parameters_fingerprint',$11::text,
			                      'expected_usage',$12::jsonb,'maximum_usage',$13::jsonb)
			   || CASE WHEN $14='' OR NOT EXISTS (SELECT 1 FROM public.schema_migrations WHERE version=83)
			           THEN jsonb_build_object('pricing_rule',$10::jsonb) ELSE '{}'::jsonb END)`,
			id, userID, offeringID, parameters, result.QuotedPoints, quote.MaxPoints.String(), result.ExpiresAt, keyID,
			contract.ID, rule, fingerprint, quoteUsage(quote.Expected), quoteUsage(quote.Maximum), priceID)
		if err != nil {
			return ModelQuote{}, ErrCatalogStorage
		}
		if len(contract.CatalogVideoTariffs) != 0 && result.CatalogEstimatedPoints != "" {
			result.QuotedPoints = result.CatalogEstimatedPoints
		}
		return result, nil
	}
	_, err = tx.Exec(ctx, `INSERT INTO public.quotes
		(id,user_id,offering_id,price_version_id,validated_parameters,quoted_points,max_points,expires_at,evidence_eligible,created_at,api_key_id)
		VALUES ($1,$2,$3,$4,$5,$6::text::numeric,$7::text::numeric,$8,true,$9,NULLIF($10,'')::uuid)`,
		id, userID, version.OfferingID, version.ID, parameters, result.QuotedPoints, quote.MaxPoints.String(), result.ExpiresAt, now, keyID)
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
	if len(contract.CatalogVideoTariffs) != 0 && result.CatalogEstimatedPoints != "" {
		result.QuotedPoints = result.CatalogEstimatedPoints
	}
	return result, nil
}

type xiaoxiaoVideoQuoteRates struct {
	Rates  map[string]string `json:"rates"`
	Markup string            `json:"markup_percent"`
}

type xiaoxiaoVideoTariffs struct {
	Tariffs map[string]pricing.VideoTariff `json:"tariffs"`
	Markup  string                         `json:"markup_percent"`
}

// Called only after the shared quote path validates the entire parameter
// object and fixes the requested duration. The result excludes references
// because only the exact, prompt-only video contract can supply these rates.
func xiaoxiaoQuoteCatalogEstimate(contract pricing.Contract, parameters []byte, seconds uint64) string {
	if len(contract.CatalogVideoTariffs) != 0 && contract.StatementOnly {
		tariff, ok := contract.CatalogVideoTariffs[xiaoxiaoSelectedVideoResolution(contract, parameters)]
		if !ok {
			return ""
		}
		// Reference inputs are not currently published for these contracts.
		amount, err := pricing.EstimateVideoTariff(tariff, seconds, 0, contract.CatalogQuoteMarkup)
		if err != nil {
			return ""
		}
		return amount.String()
	}
	if len(contract.CatalogVideoQuoteRates) == 0 || !contract.StatementOnly || seconds == 0 {
		return ""
	}
	if _, ok := normalizeXiaoxiaoMarkup(contract.CatalogQuoteMarkup); !ok {
		return ""
	}
	rate, ok := new(big.Rat).SetString(xiaoxiaoSelectedCatalogVideoRate(contract, parameters))
	if !ok {
		return ""
	}
	total := rate.Mul(rate, xiaoxiaoMarkupFactor(contract.CatalogQuoteMarkup))
	total.Mul(total, new(big.Rat).SetInt(new(big.Int).SetUint64(seconds)))
	micro := total.Mul(total, big.NewRat(1_000_000, 1))
	return new(big.Rat).SetFrac(new(big.Int).Quo(micro.Num(), micro.Denom()), big.NewInt(1_000_000)).FloatString(6)
}

func xiaoxiaoSelectedVideoResolution(contract pricing.Contract, parameters []byte) string {
	var selection struct {
		Resolution *string `json:"resolution"`
	}
	if json.Unmarshal(parameters, &selection) != nil {
		return ""
	}
	if selection.Resolution != nil {
		return *selection.Resolution
	}
	spec := contract.AllowedParameters["resolution"]
	if spec.Default == "" && len(spec.Values) == 1 {
		return spec.Values[0]
	}
	return spec.Default
}

func xiaoxiaoSelectedCatalogVideoRate(contract pricing.Contract, parameters []byte) string {
	var selection struct {
		Resolution *string `json:"resolution"`
	}
	if json.Unmarshal(parameters, &selection) != nil {
		return ""
	}
	resolution := contract.AllowedParameters["resolution"].Default
	if selection.Resolution != nil {
		resolution = *selection.Resolution
	}
	return contract.CatalogVideoQuoteRates[resolution]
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
	return readQuoteModelForIdentity(ctx, db, query, modelID, now, false)
}

func readQuoteModelForIdentity(ctx context.Context, db quoteReader, query, modelID string, now time.Time, byOffering bool) (pricing.Contract, pricing.Version, []byte, error) {
	if !validIdentifier(modelID, 160) || (byOffering && !validCatalogUUID(modelID)) {
		return pricing.Contract{}, pricing.Version{}, nil, ErrReviewUnavailable
	}
	activation, err := readActivation(ctx, db, modelID, now, byOffering)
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

// Video duration options are shortcuts within an inclusive integer range.
// Keep other numeric dimensions, such as image counts and FPS, unchanged.
func videoDurationStepShortcuts(minimum, maximum, step uint64, alignZero bool) []uint64 {
	if step <= 1 || minimum == 0 || minimum > maximum {
		return nil
	}
	start := minimum
	if alignZero && start%step != 0 {
		delta := step - start%step
		if maximum-start < delta {
			return nil
		}
		start += delta
	}
	var shortcuts []uint64
	for n := start; n <= maximum && len(shortcuts) < 100; {
		shortcuts = append(shortcuts, n)
		if maximum-n < step {
			break
		}
		n += step
	}
	return shortcuts
}

func normalizeVideoDurationShortcuts(contract pricing.Contract) pricing.Contract {
	if contract.FlexibleVideo {
		return contract
	}
	spec, ok := contract.AllowedParameters["count"]
	if !ok || len(spec.Numbers) == 0 && (spec.Step <= 1 || spec.Maximum == 0) {
		return contract
	}
	contract.AllowedParameters = maps.Clone(contract.AllowedParameters)
	if len(spec.Numbers) > 0 {
		spec.Minimum, spec.Maximum = slices.Min(spec.Numbers), slices.Max(spec.Numbers)
		spec.Shortcuts = append([]uint64(nil), spec.Numbers...)
	} else if len(spec.Shortcuts) == 0 {
		spec.Shortcuts = videoDurationStepShortcuts(max(uint64(1), spec.Minimum), spec.Maximum, spec.Step, false)
	}
	spec.Numbers, spec.Step = nil, 0
	contract.AllowedParameters["count"] = spec
	if contract.Unit == pricing.Second {
		contract.FixedMaximum = spec.Maximum
	}
	return contract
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
	if activation.Capability == "video_generation" {
		contract = normalizeVideoDurationShortcuts(contract)
	}
	contract.Configured = true
	contract.CurrentConfiguration = activation.CurrentConfiguration
	contract.VideoReferenceImage = activation.Capability == "video_generation" && reviewedVideoReference(activation.Constraints)
	if len(contract.CatalogVideoTariffs) != 0 {
		reserve, valid := xiaoxiaoCompositeReserveRule(contract.CatalogVideoTariffs, contract.AllowedParameters["resolution"].Values, contract.CatalogQuoteMarkup)
		if !valid || !equalXiaoxiaoRules(reserve, activation.Price.Rule) {
			return pricing.Contract{}, ErrReviewUnavailable
		}
	}
	if len(contract.CatalogVideoQuoteRates) > 0 {
		highest, complete := xiaoxiaoHighestVideoRate(contract.AllowedParameters["resolution"].Values, contract.CatalogVideoQuoteRates)
		reserveRule, valid := xiaoxiaoVideoReserveRule(highest, contract.CatalogQuoteMarkup)
		if !complete || !valid || !equalXiaoxiaoRules(reserveRule, activation.Price.Rule) {
			return pricing.Contract{}, ErrReviewUnavailable
		}
	}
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
	if row.capability == "video_generation" {
		contract = normalizeVideoDurationShortcuts(contract)
	}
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
		FlexibleVideo bool            `json:"xiaoxiao_flexible_video"`
		QuoteContract json.RawMessage `json:"quote_contract"`
		VideoRates    json.RawMessage `json:"xiaoxiao_video_quote_rates"`
		VideoTariffs  json.RawMessage `json:"xiaoxiao_video_tariffs"`
	}
	var q struct {
		FixedMaximum    uint64                           `json:"fixed_maximum"`
		PlatformMaximum uint64                           `json:"platform_maximum"`
		RequestSeconds  bool                             `json:"request_seconds,omitempty"`
		OptionalSeconds bool                             `json:"optional_seconds,omitempty"`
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
	contract := pricing.Contract{ID: id, Unit: unit,
		AllowedParameters: q.Parameters, FixedMaximum: q.FixedMaximum, PlatformMaximum: q.PlatformMaximum, ReviewMaxPoints: maxPoints, RequestSeconds: q.RequestSeconds, OptionalSeconds: q.OptionalSeconds, ParameterPairs: q.ParameterPairs,
		StatementOnly: xiaoxiaoStatementConstraints(constraints), FlexibleVideo: input.FlexibleVideo}
	if len(input.VideoTariffs) > 0 {
		var tariffs xiaoxiaoVideoTariffs
		if !contract.StatementOnly || len(input.VideoRates) != 0 || strictJSON(input.VideoTariffs, &tariffs) != nil {
			return pricing.Contract{}, ErrReviewUnavailable
		}
		reserve, ok := xiaoxiaoCompositeReserveRule(tariffs.Tariffs, q.Parameters["resolution"].Values, tariffs.Markup)
		if !ok || reserve.Unit != unit {
			return pricing.Contract{}, ErrReviewUnavailable
		}
		contract.CatalogVideoTariffs, contract.CatalogQuoteMarkup = tariffs.Tariffs, tariffs.Markup
	}
	if len(input.VideoRates) > 0 {
		var rates xiaoxiaoVideoQuoteRates
		if !contract.StatementOnly || !q.RequestSeconds || unit != pricing.Second || strictJSON(input.VideoRates, &rates) != nil {
			return pricing.Contract{}, ErrReviewUnavailable
		}
		if _, ok := xiaoxiaoHighestVideoRate(q.Parameters["resolution"].Values, rates.Rates); !ok {
			return pricing.Contract{}, ErrReviewUnavailable
		}
		if percent, ok := normalizeXiaoxiaoMarkup(rates.Markup); !ok || percent != rates.Markup {
			return pricing.Contract{}, ErrReviewUnavailable
		}
		contract.CatalogVideoQuoteRates, contract.CatalogQuoteMarkup = rates.Rates, rates.Markup
	}
	return contract, nil
}

func validateQuoteContract(contract pricing.Contract, version pricing.Version) error {
	parameters := make(map[string]any, len(contract.AllowedParameters))
	for name, spec := range contract.AllowedParameters {
		if spec.Boolean {
			parameters[name] = spec.Default == "true"
		} else if len(spec.Numbers) > 0 {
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
