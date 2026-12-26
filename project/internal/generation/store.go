package generation

import (
	"context"
	"encoding/json"
	"errors"
	"reflect"
	"regexp"
	"slices"
	"strings"

	"ai-drama-studio-server/internal/apikey"
	"ai-drama-studio-server/internal/models"
	"ai-drama-studio-server/internal/pricing"
	"ai-drama-studio-server/internal/wallet"
	"github.com/jackc/pgx/v5"
)

var (
	errSerialAdmission       = errors.New("admission requires exclusive accounting lock")
	ErrQuoteUsageUnavailable = errors.New("quote has no independently verified, persisted expected and maximum billable usage")
	ErrStoreInput            = errors.New("invalid generation reservation input")
	ErrStoreConflict         = errors.New("generation idempotency key or quote already used")
)

var storeUUID = regexp.MustCompile(`^[0-9a-fA-F]{8}(-[0-9a-fA-F]{4}){3}-[0-9a-fA-F]{12}$`)
var storeDigest = regexp.MustCompile(`^[0-9a-f]{64}$`)

// ReserveRequest contains authenticated identifiers, actual normalized request
// parameters and the service-computed canonical request fingerprint.
type ReserveRequest struct {
	UserID, KeyID, QuoteID, IdempotencyKey, RequestFingerprint string
	RequestParameters                                          json.RawMessage
}

type ReservedJob struct {
	JobID, CallID, ReservationID string
	Replayed                     bool
}

type PostpayRequest struct {
	ReserveRequest
	ModelID, Capability, Endpoint, CredentialScope string
	AcceptedModel                                  models.AcceptedModel
	autoQuote                                      bool
	rawMedia                                       bool
	rawGeminiImage                                 bool
	referenceVideoPresent                          bool   // derived from submitted media
	referenceVideoSeconds                          uint64 // measured from the exact submitted media
	materialPricePresence                          map[string]bool
	videoUpscale                                   string
	legacyRequestFingerprint                       string // compare only for same-offering replay; never write
	parallelText                                   bool   // internal, only for no-hold unlimited-Key admissions
	textStream                                     bool   // client requested streaming; fixed wallet hold
	xiaoxiaoQuotaPerCNY                            uint64 // trusted server setting for new dispatches only
}

type PostpayJob struct {
	ReservedJob
	UpstreamModel   string
	CredentialScope string
	Price           pricing.Version
	QuotedUsage     pricing.Usage
	reviewID        string
	activationID    string
	currentConfig   bool
	catalogModel    json.RawMessage
	constraints     json.RawMessage
	priceSource     models.PriceSource
	rawParameters   json.RawMessage
	xiaoxiaoTerms   *xiaoxiaoStatementTerms
}

// Store persists admission and accounting.
type Store struct {
	Wallet wallet.ReservationService
}

// AdmitPostpayTx records the job and its only dispatch intent before a paid request.
// The caller must roll back on error.
func (s Store) AdmitPostpayTx(ctx context.Context, tx pgx.Tx, req PostpayRequest) (PostpayJob, error) {
	var job PostpayJob
	parameters := strings.TrimSpace(string(req.RequestParameters))
	upscale := req.videoUpscale != ""
	target := req.AcceptedModel
	if target.OfferingID != "" && (!storeUUID.MatchString(target.OfferingID) || target.LegacyID != req.ModelID) ||
		target.OfferingID == "" && target.CallName != "" {
		return job, ErrStoreInput
	}
	resolvedUpscale := target.VideoUpscale(req.ModelID)
	if (resolvedUpscale != "") != upscale || upscale &&
		(req.videoUpscale != resolvedUpscale || req.Capability != "video_generation" ||
			req.Endpoint != "video_generation" || !req.rawMedia || req.KeyID == "" || req.autoQuote || req.QuoteID != "") {
		return job, ErrStoreInput
	}
	if tx == nil || !storeUUID.MatchString(req.UserID) || (req.KeyID != "" && !storeUUID.MatchString(req.KeyID)) ||
		(req.autoQuote && (req.QuoteID != "" || req.Capability == "text" || (req.KeyID != "") != req.rawMedia)) ||
		(req.rawMedia && !req.autoQuote && !upscale) ||
		(req.Capability == "text" && req.QuoteID != "") || (req.Capability != "text" && !req.autoQuote && !upscale && !storeUUID.MatchString(req.QuoteID)) ||
		len(req.IdempotencyKey) == 0 || len(req.IdempotencyKey) > 128 || strings.ContainsRune(req.IdempotencyKey, 0) ||
		!storeDigest.MatchString(req.RequestFingerprint) ||
		len(req.RequestParameters) > 64<<10 && (!req.rawMedia || len(req.RequestParameters) > 1<<20) ||
		!strings.HasPrefix(parameters, "{") || !json.Valid(req.RequestParameters) || req.ModelID == "" {
		return job, ErrStoreInput
	}
	req.UserID, req.KeyID, req.QuoteID = strings.ToLower(req.UserID), strings.ToLower(req.KeyID), strings.ToLower(req.QuoteID)
	r := repository{tx: tx}
	if req.parallelText {
		if req.textStream {
			return job, errSerialAdmission
		}
		if req.Capability != "text" || req.KeyID == "" || req.QuoteID != "" {
			return job, ErrStoreInput
		}
		if err := r.lockParallelTextUser(ctx, req.UserID, req.IdempotencyKey); err != nil {
			return job, err
		}
	} else if err := r.lockUser(ctx, req.UserID); err != nil {
		return job, err
	}
	old, err := r.findReplayForOffering(ctx, req.ReserveRequest, target.OfferingID)
	if err == nil {
		quoteMatches := old.QuoteID == req.QuoteID && old.ParametersMatch
		// The gateway creates its quote inside this transaction; only the full
		// protocol-tagged request fingerprint exists on both sides of a retry.
		if req.rawMedia && !upscale {
			quoteMatches = old.QuoteID != ""
		}
		fingerprintMatches := old.RequestFingerprint == req.RequestFingerprint || target.OfferingID != "" && old.OfferingMatches &&
			req.legacyRequestFingerprint != "" && old.RequestFingerprint == req.legacyRequestFingerprint
		if old.ReservationID != "" || old.CallID == "" || !fingerprintMatches || old.KeyID != req.KeyID || !quoteMatches ||
			(target.OfferingID != "" && !old.OfferingMatches) {
			return job, ErrStoreConflict
		}
		if err := r.lockAcceptedCallName(ctx, target); err != nil {
			return job, err
		}
		job.ReservedJob = ReservedJob{JobID: old.JobID, CallID: old.CallID, Replayed: true}
		return job, nil
	}
	if !errors.Is(err, pgx.ErrNoRows) {
		return job, err
	}
	schema, err := models.ReadAdmissionSchema(ctx, tx)
	if err != nil {
		return job, err
	}
	offeringID := target.OfferingID
	if offeringID != "" {
		err = r.lockAcceptedOffering(ctx, target, req.Capability)
	} else {
		offeringID, err = r.postpayOffering(ctx, req.ModelID, req.Capability)
	}
	if err != nil {
		return job, err
	}
	now, err := r.generationAdmissionTime(ctx, req.UserID, req.KeyID)
	if err != nil {
		return job, err
	}
	quoted := "0"
	maximum := ""
	var mediaQuote QuoteEvidenceInput
	activation, err := models.ReadActivationForAdmission(ctx, tx, offeringID, now, schema)
	configured := err == nil
	if err != nil && !errors.Is(err, models.ErrReviewUnavailable) {
		return job, err
	}
	if configured {
		if err := job.useActivation(req, activation, offeringID); err != nil {
			return job, err
		}
	}
	if upscale {
		// This legacy route is billed by source duration. Neither the output
		// settings nor the upload byte limit proves a maximum source duration.
		return job, ErrAdmission
	} else if req.Capability == "text" {
		if !configured {
			job.Price, _, err = models.ReadTextPriceByOffering(ctx, tx, offeringID, now)
			if err != nil {
				return job, err
			}
		}
	} else {
		if req.autoQuote {
			var platform struct {
				Owned bool `json:"platform_owned"`
			}
			if configured && json.Unmarshal(activation.Constraints, &platform) != nil {
				return job, ErrAdmission
			}
			if req.rawMedia || platform.Owned {
				contract, _, _, err := models.ReadReservationQuoteModelByOffering(ctx, tx, offeringID, now)
				if err != nil {
					return job, err
				}
				var media struct {
					VideoPrompt   string          `json:"platform_video_prompt"`
					XiaoxiaoVideo json.RawMessage `json:"xiaoxiao_video_contract"`
					PlatformOwned bool            `json:"platform_owned"`
				}
				if configured && json.Unmarshal(activation.Constraints, &media) != nil {
					return job, ErrAdmission
				}
				if req.rawGeminiImage {
					// The native request explicitly contains both options, even when
					// their historical values are omitted from the intent fingerprint.
					var fields map[string]json.RawMessage
					if json.Unmarshal(req.RequestParameters, &fields) != nil || fields == nil {
						return job, ErrStoreInput
					}
					for name, legacy := range geminiImageDefaultOptions {
						if name == "size" {
							if _, ok := contract.AllowedParameters["resolution"]; ok {
								if fields["size"] != nil {
									fields["resolution"] = fields["size"]
									delete(fields, "size")
								}
								name = "resolution"
							}
						}
						if _, allowed := contract.AllowedParameters[name]; allowed && fields[name] == nil {
							fields[name], _ = json.Marshal(legacy)
						}
					}
					req.RequestParameters, _ = json.Marshal(fields)
				}
				// Xiaoxiao image defaults are explicit. In particular, one optional
				// quality choice without a configured default must stay omitted.
				_, quality := contract.AllowedParameters["quality"]
				useConfiguredDefaults := media.VideoPrompt != "" || configured &&
					activation.CredentialScope == models.XiaoxiaoCatalogScope && (req.Capability == "image_generation" && quality || len(media.XiaoxiaoVideo) != 0)
				if media.PlatformOwned && job.Price.Rule.Unit == pricing.Image {
					var fields map[string]json.RawMessage
					if json.Unmarshal(req.RequestParameters, &fields) != nil || fields == nil || fields["n"] != nil && fields["count"] != nil {
						return job, ErrStoreInput
					}
					if fields["n"] != nil {
						fields["count"] = fields["n"]
						delete(fields, "n")
					}
					req.RequestParameters, _ = json.Marshal(fields)
				}
				if activation.CredentialScope == models.XiaoxiaoCatalogScope && !req.rawGeminiImage && !media.PlatformOwned {
					req.RequestParameters, err = xiaoxiaoMediaQuoteParameters(req.RequestParameters, contract)
				} else {
					req.RequestParameters, err = normalizeRawMediaQuoteParameters(req.Capability, req.RequestParameters, contract.AllowedParameters, useConfiguredDefaults || media.PlatformOwned)
				}
				if err != nil {
					return job, err
				}
				if err := bindReferenceVideoPrice(&req, job.Price.Rule); err != nil {
					return job, err
				}
				job.rawParameters = req.RequestParameters
			}
			quote, err := models.CreateReviewedQuoteByOfferingTx(ctx, tx, req.UserID, req.KeyID, offeringID, req.RequestParameters, now)
			if err != nil {
				return job, err
			}
			req.QuoteID = quote.ID
		}
		if !req.autoQuote {
			if err := bindReferenceVideoPrice(&req, job.Price.Rule); err != nil {
				return job, err
			}
		}
		quote, err := r.lockQuote(ctx, req.ReserveRequest)
		if err != nil {
			return job, err
		}
		if quote.consumed {
			return job, ErrStoreConflict
		}
		if quote.OfferingID != offeringID || !now.Before(quote.ExpiresAt) {
			return job, ErrAdmission
		}
		verified, err := r.verifyQuote(ctx, req.ReserveRequest, quote, now, true, job.activationID)
		if err != nil {
			return job, err
		}
		if configured && !verified.Price.Equal(job.Price) {
			return job, ErrQuoteEvidence
		}
		job.Price, job.QuotedUsage = verified.Price, verified.StoredExpected
		maximum = verified.Quote.MaxPoints.String()
		mediaQuote = verified
	}
	if job.Price.OfferingID != offeringID {
		return job, ErrAdmission
	}
	targetMaximum := activation.MaxPoints
	if !configured {
		if err = r.postpayTarget(ctx, req, &job, now, &targetMaximum); err != nil {
			return job, err
		}
	}
	// Legacy response-priced jobs may still settle, but admitting a new
	// Xiaoxiao job requires explicitly saved statement pricing.
	if job.CredentialScope == models.XiaoxiaoCatalogScope && job.priceSource.BillingMode == models.BillingXiaoxiaoStatement {
		if err := job.freezeXiaoxiaoStatement(req.xiaoxiaoQuotaPerCNY); err != nil {
			return job, err
		}
	}
	// A request-priced text call costs one request regardless of transport.
	// Token/tiered text has no trusted amount at admission. Do not use a model
	// ceiling as the wallet requirement or apply any media reserve rules to it.
	if req.Capability == "text" && job.Price.Rule.Unit == pricing.Request {
		job.QuotedUsage = pricing.Usage{Requests: 1}
		points, err := pricing.Calculate(job.Price.Rule, job.QuotedUsage)
		if err != nil {
			return PostpayJob{}, err
		}
		quoted = points.String()
	}
	var required wallet.Amount
	if req.Capability == "text" {
		required, err = wallet.ParseAmount(quoted)
		if err != nil {
			return PostpayJob{}, err
		}
		if req.textStream {
			// The fixed hold is independent of the model's token price.
			required, err = wallet.ParseAmount("1")
			if err != nil {
				return PostpayJob{}, err
			}
			quoted = required.String()
		}
	} else {
		ledgerPriced := job.priceSource.PriceMultiplier != "" && job.priceSource.BillingMode != models.BillingResponseUsage
		canSettle := models.SupportsDispatchBilling(req.Capability, job.Price.Rule.Unit, ledgerPriced) ||
			job.priceSource.BillingMode == models.BillingResponseUsage && models.SupportsResponseBilling(req.Capability, job.Price.Rule.Unit) ||
			job.xiaoxiaoTerms != nil && models.SupportsResponseBilling(req.Capability, job.Price.Rule.Unit)
		if !canSettle || job.xiaoxiaoTerms != nil && !configured && (req.Capability == "image_generation" || req.Capability == "image_edit") &&
			!models.XiaoxiaoConfirmedImageReservation(job.UpstreamModel, req.Capability, job.priceSource.Specification) {
			return PostpayJob{}, ErrAdmission
		}
		required, err = pricing.MediaReservation(mediaQuote.contract, job.Price, req.RequestParameters, mediaQuote.StoredExpected, mediaQuote.StoredMaximum)
		if err != nil {
			return PostpayJob{}, ErrAdmission
		}
		quoted = required.String()
	}
	// Only requests that cannot create a hold and have an unlimited Key may
	// share accounting locks. All other requests retry in the exclusive path.
	if req.parallelText {
		if postpayWalletHold(job.Price.Rule.Unit, job.priceSource.PriceMultiplier != "", false, required).Sign() != 0 {
			return job, errSerialAdmission
		}
		if err := r.lockUnlimitedKey(ctx, req.KeyID, req.UserID); err != nil {
			return job, err
		}
	}
	if req.KeyID != "" {
		if maximum == "" {
			maximum = targetMaximum
		}
		if req.Capability != "text" || job.xiaoxiaoTerms != nil && required.Sign() > 0 {
			// Use the provisional liability, not the model-wide maximum, for a
			// valid media request. Admission and the worker lock the same owner.
			maximum = required.String()
		}
		if err := r.checkKeyLiabilities(ctx, req.KeyID, req.UserID, offeringID, maximum, schema.Activation); err != nil {
			return job, err
		}
	}
	// Reject unfunded known prices (including legacy request-priced media)
	// before consuming a quote or writing an intent. Unknown amounts only
	// need a positive balance. Replays do not dispatch or charge again.
	if req.parallelText {
		err = r.requireSharedWalletFunds(ctx, req.UserID, required)
	} else if req.Capability != "text" {
		err = r.requireMediaWalletFunds(ctx, req.UserID, required)
	} else {
		err = r.requireWalletFunds(ctx, req.UserID, required)
	}
	if err != nil {
		return job, err
	}
	if req.QuoteID != "" {
		if err = r.consumeQuote(ctx, req.ReserveRequest, job.Price.RetiredAt); err != nil {
			return job, err
		}
	}
	hold := postpayWalletHold(job.Price.Rule.Unit, job.priceSource.PriceMultiplier != "", false, required)
	if req.Capability == "text" && req.textStream {
		hold = required
	}
	if req.Capability != "text" {
		hold = required
	}
	if err = r.insertPostpayIntent(ctx, req, &job, quoted, hold); err != nil {
		return PostpayJob{}, err
	}
	if hold.Sign() > 0 {
		if err = wallet.HoldPostpayTx(ctx, tx, req.UserID, job.JobID, hold); err != nil {
			return PostpayJob{}, err
		}
	}
	return job, nil
}

func videoDurationAbsent(parameters json.RawMessage) bool {
	var fields map[string]json.RawMessage
	return json.Unmarshal(parameters, &fields) == nil && fields != nil &&
		fields["count"] == nil && fields["duration"] == nil && fields["seconds"] == nil
}

// Fixed request fees are held regardless of billing provenance. The other
// supported hold is ledger-priced, quoted seconds (not source-video upscaling).
func postpayWalletHold(unit pricing.Unit, ledgerPriced, upscale bool, required wallet.Amount) wallet.Amount {
	if !upscale && (unit == pricing.Request || unit == pricing.Image || unit == pricing.Second && ledgerPriced) {
		return required
	}
	return wallet.Amount{}
}

func (job *PostpayJob) useActivation(req PostpayRequest, a models.Activation, offeringID string) error {
	validBilling := a.PriceSource.PriceMultiplier != "" && models.SupportsDispatchBilling(req.Capability, a.Price.Rule.Unit, true)
	if a.CredentialScope == models.XiaoxiaoCatalogScope && a.PriceSource.BillingMode == models.BillingResponseUsage {
		contract, _, err := readContract(dispatchRecord{Model: a.UpstreamModel, Capability: req.Capability, Scope: a.CredentialScope,
			Catalog: a.Catalog, Constraints: a.Constraints, BillingMode: a.PriceSource.BillingMode})
		validBilling = err == nil && a.PriceSource.Provider == "xiaoxiao" && a.Price.Rule.Unit == contract.xiaoxiaoBillingUnit(req.Capability)
	}
	if a.CredentialScope == models.XiaoxiaoCatalogScope && a.PriceSource.BillingMode == models.BillingXiaoxiaoStatement {
		_, validBilling = a.PriceSource.XiaoxiaoStatementPercent()
	}
	if a.ID == "" || a.Price.ID == "" || a.Price.OfferingID != offeringID || !a.SupportsDispatchRoute(req.Capability, req.Endpoint) ||
		a.CredentialScope == "" || a.UpstreamModel == "" || len(a.Catalog) == 0 || len(a.Constraints) == 0 ||
		(req.CredentialScope != "" && req.CredentialScope != a.CredentialScope) || !validBilling {
		return ErrAdmission
	}
	var kind struct {
		Upscale string `json:"video_upscale"`
	}
	upscaleTarget := a.UpstreamModel == req.ModelID
	if req.AcceptedModel.OfferingID != "" {
		upscaleTarget = a.CredentialScope == models.AICostPrimaryScope && models.VideoUpscaleResolution(a.UpstreamModel) == req.videoUpscale
	}
	if json.Unmarshal(a.Constraints, &kind) != nil || kind.Upscale != req.videoUpscale || req.videoUpscale != "" &&
		(!upscaleTarget || a.Price.Rule.Unit != pricing.Second || a.MaxPoints != "") {
		return ErrAdmission
	}
	if kind.Upscale != "" {
		if _, _, err := readContract(dispatchRecord{Capability: a.Capability, Model: a.UpstreamModel,
			Scope: a.CredentialScope, Catalog: a.Catalog, Constraints: a.Constraints, LedgerPriced: true}); err != nil {
			return err
		}
	}
	job.activationID, job.UpstreamModel, job.CredentialScope = a.ID, a.UpstreamModel, a.CredentialScope
	job.currentConfig = a.CurrentConfiguration
	job.catalogModel, job.constraints, job.priceSource, job.Price = a.Catalog, a.Constraints, a.PriceSource, a.Price
	return nil
}

// ReserveTx runs in a caller-owned transaction. Any error requires rollback.
// A successful new job stays queued until dispatch claims it and persists
// the first upstream call. Replays return the committed job and any first call.
func (s Store) ReserveTx(ctx context.Context, tx pgx.Tx, req ReserveRequest) (ReservedJob, error) {
	parameters := strings.TrimSpace(string(req.RequestParameters))
	if tx == nil || (reflect.ValueOf(tx).Kind() == reflect.Pointer && reflect.ValueOf(tx).IsNil()) || !storeUUID.MatchString(req.UserID) || !storeUUID.MatchString(req.QuoteID) ||
		(req.KeyID != "" && !storeUUID.MatchString(req.KeyID)) ||
		len(req.IdempotencyKey) == 0 || len(req.IdempotencyKey) > 128 || strings.ContainsRune(req.IdempotencyKey, 0) ||
		!storeDigest.MatchString(req.RequestFingerprint) || len(req.RequestParameters) > 64<<10 ||
		!strings.HasPrefix(parameters, "{") || !json.Valid(req.RequestParameters) {
		return ReservedJob{}, ErrStoreInput
	}
	req.UserID = strings.ToLower(req.UserID)
	req.QuoteID = strings.ToLower(req.QuoteID)
	req.KeyID = strings.ToLower(req.KeyID)
	r := repository{tx: tx}
	if err := r.lockUser(ctx, req.UserID); err != nil {
		return ReservedJob{}, err
	}
	old, err := r.findReplay(ctx, req)
	if err == nil {
		if old.RequestFingerprint != req.RequestFingerprint || old.QuoteID != req.QuoteID || old.KeyID != req.KeyID || !old.ParametersMatch {
			return ReservedJob{}, ErrStoreConflict
		}
		return ReservedJob{JobID: old.JobID, CallID: old.CallID, ReservationID: old.ReservationID, Replayed: true}, nil
	}
	if !errors.Is(err, pgx.ErrNoRows) {
		return ReservedJob{}, err
	}
	if err = models.CheckQuoteAvailability(ctx, tx); errors.Is(err, models.ErrReviewUnavailable) {
		return ReservedJob{}, ErrQuoteUsageUnavailable
	} else if err != nil {
		return ReservedJob{}, err
	}
	quote, err := r.lockQuote(ctx, req)
	if err != nil {
		return ReservedJob{}, err
	}
	if quote.consumed {
		return ReservedJob{}, ErrStoreConflict
	}
	capability, err := r.lockOffering(ctx, quote.OfferingID)
	if err != nil {
		return ReservedJob{}, err
	}
	now, err := r.generationAdmissionTime(ctx, req.UserID, req.KeyID)
	if err != nil {
		return ReservedJob{}, err
	}
	if !now.Before(quote.ExpiresAt) {
		return ReservedJob{}, ErrAdmission
	}
	verified, err := r.verifyQuote(ctx, req, quote, now, false, "")
	if err != nil {
		return ReservedJob{}, err
	}
	if req.KeyID != "" {
		available, err := r.activationAvailable(ctx)
		if err != nil {
			return ReservedJob{}, err
		}
		if available {
			if err := r.checkKeyLiabilities(ctx, req.KeyID, req.UserID, quote.OfferingID, verified.Quote.MaxPoints.String(), available); err != nil {
				return ReservedJob{}, err
			}
		}
	}
	jobID, reservationID, err := r.reservationIDs(ctx)
	if err != nil {
		return ReservedJob{}, err
	}
	service := s.Wallet
	if service.Key.Reserve == nil {
		service.Key.Reserve = apikey.ReserveTx
	}
	if _, err = service.ReserveTx(ctx, tx, wallet.ReserveInput{
		ID: reservationID, UserID: req.UserID, KeyID: req.KeyID, QuoteID: req.QuoteID,
		OfferingID: quote.OfferingID, Points: verified.Quote.MaxPoints.String(),
	}); err != nil {
		return ReservedJob{}, err
	}
	if err = r.consumeQuote(ctx, req, verified.Price.RetiredAt); err != nil {
		return ReservedJob{}, err
	}
	job := ReservedJob{JobID: jobID, ReservationID: reservationID}
	if err = r.insertJob(ctx, req, job, verified, capability); err != nil {
		return ReservedJob{}, err
	}
	return job, nil
}

// bindReferenceVideoPrice adds a server-derived pricing dimension after
// normalization. The dispatch body never accepts this synthetic field.
func bindReferenceVideoPrice(req *PostpayRequest, rule pricing.Rule) error {
	if rule.AdditivePrices != nil {
		var fields map[string]json.RawMessage
		for _, dimension := range rule.AdditivePrices.Dimensions {
			if !pricing.IsMaterialPresencePrice(dimension.Field) {
				continue
			}
			if req.Capability != "video_generation" {
				return ErrAdmission
			}
			if fields == nil && (json.Unmarshal(req.RequestParameters, &fields) != nil || fields == nil) {
				return ErrStoreInput
			}
			fields[dimension.Field], _ = json.Marshal(req.materialPricePresence[dimension.Field])
		}
		if fields != nil {
			req.RequestParameters, _ = json.Marshal(fields)
		}
	}
	if pricing.HasReferenceVideoSeconds(rule) {
		if req.Capability != "video_generation" {
			return ErrAdmission
		}
		var fields map[string]json.RawMessage
		if json.Unmarshal(req.RequestParameters, &fields) != nil || fields == nil {
			return ErrStoreInput
		}
		if req.referenceVideoSeconds > 0 && req.referenceVideoSeconds <= pricing.MaxReferenceVideoSeconds {
			fields["reference_video_seconds"], _ = json.Marshal(req.referenceVideoSeconds)
		}
		req.RequestParameters, _ = json.Marshal(fields)
	}
	if rule.MediaPrices == nil || !slices.Contains(rule.MediaPrices.Fields, "reference_video") {
		return nil
	}
	if req.Capability != "video_generation" {
		return ErrAdmission
	}
	var fields map[string]json.RawMessage
	if json.Unmarshal(req.RequestParameters, &fields) != nil || fields == nil {
		return ErrStoreInput
	}
	fields["reference_video"], _ = json.Marshal(req.referenceVideoPresent)
	req.RequestParameters, _ = json.Marshal(fields)
	return nil
}
