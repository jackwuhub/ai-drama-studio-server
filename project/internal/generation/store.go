package generation

import (
	"context"
	"encoding/json"
	"errors"
	"reflect"
	"regexp"
	"strings"

	"ai-drama-studio-server/internal/apikey"
	"ai-drama-studio-server/internal/models"
	"ai-drama-studio-server/internal/pricing"
	"ai-drama-studio-server/internal/wallet"
	"github.com/jackc/pgx/v5"
)

var (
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
	videoUpscale                                   string
	legacyRequestFingerprint                       string // compare only for same-offering replay; never write
	asyncJobID                                     string // trusted queue identity, never from public JSON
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
	if err := r.lockUser(ctx, req.UserID); err != nil {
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
	if err = models.CheckQuoteAvailability(ctx, tx); err != nil {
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
	ledgerOnlyDuration := false
	activation, err := models.ReadActivationByOffering(ctx, tx, offeringID, now)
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
		if !configured {
			return job, ErrAdmission
		}
		job.rawParameters = req.RequestParameters
	} else if req.Capability == "text" {
		if !configured {
			job.Price, _, err = models.ReadTextPriceByOffering(ctx, tx, offeringID, now)
			if err != nil {
				return job, err
			}
		}
	} else {
		if req.autoQuote {
			if req.rawMedia {
				contract, _, _, err := models.ReadReservationQuoteModelByOffering(ctx, tx, offeringID, now)
				if err != nil {
					return job, err
				}
				var media struct {
					VideoPrompt string `json:"platform_video_prompt"`
				}
				if configured && req.Capability == "video_generation" && json.Unmarshal(activation.Constraints, &media) != nil {
					return job, ErrAdmission
				}
				req.RequestParameters, err = normalizeRawMediaQuoteParameters(req.Capability, req.RequestParameters, contract.AllowedParameters, media.VideoPrompt != "")
				if err != nil {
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
		if configured && verified.Price != job.Price {
			return job, ErrQuoteEvidence
		}
		job.Price, job.QuotedUsage = verified.Price, verified.StoredExpected
		quoted = verified.Quote.QuotedPoints.String()
		maximum = verified.Quote.MaxPoints.String()
		if configured && req.Capability == "video_generation" && verified.Price.Rule.Unit == pricing.Second && verified.StoredExpected.Seconds == 0 {
			var contract dispatchContract
			ledgerOnlyDuration = json.Unmarshal(activation.Constraints, &contract) == nil && contract.VideoQuote.OptionalSeconds && videoDurationAbsent(req.RequestParameters)
		}
	}
	if job.Price.OfferingID != offeringID {
		return job, ErrAdmission
	}
	actualOnly := job.priceSource.UsesActualCatalogBilling()
	targetMaximum := activation.MaxPoints
	if !configured {
		if err = r.postpayTarget(ctx, req, &job, now, &targetMaximum); err != nil {
			return job, err
		}
	}
	// A request-priced text call costs one request regardless of transport.
	// Token/tiered text and source-video upscaling have no trusted amount at
	// admission. Do not use a model ceiling as the wallet requirement.
	if req.Capability == "text" && job.Price.Rule.Unit == pricing.Request && !actualOnly {
		job.QuotedUsage = pricing.Usage{Requests: 1}
		points, err := pricing.Calculate(job.Price.Rule, job.QuotedUsage)
		if err != nil {
			return PostpayJob{}, err
		}
		quoted = points.String()
	}
	required, err := wallet.ParseAmount(quoted)
	if err != nil {
		return PostpayJob{}, err
	}
	if req.KeyID != "" {
		if maximum == "" {
			maximum = targetMaximum
		}
		if ledgerOnlyDuration || actualOnly {
			maximum = ""
		}
		if err := r.checkPostpayKey(ctx, req.KeyID, req.UserID, offeringID, maximum); err != nil {
			return job, err
		}
	}
	// Reject unfunded known prices (including legacy request-priced media)
	// before consuming a quote or writing an intent. Unknown amounts only
	// need a positive balance. Replays do not dispatch or charge again.
	if err = r.requireWalletFunds(ctx, req.UserID, required); err != nil {
		return job, err
	}
	if req.QuoteID != "" {
		if err = r.consumeQuote(ctx, req.ReserveRequest, job.Price.RetiredAt); err != nil {
			return job, err
		}
	}
	hold := postpayWalletHold(job.Price.Rule.Unit, job.priceSource.PriceMultiplier != "", upscale, required)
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
	if !upscale && (unit == pricing.Request || unit == pricing.Second && ledgerPriced) {
		return required
	}
	return wallet.Amount{}
}

func (job *PostpayJob) useActivation(req PostpayRequest, a models.Activation, offeringID string) error {
	// Direct contracts always settle against the ledger. Only the exact
	// source-video upscale contract can bypass the media quote.
	if a.ID == "" || a.Price.ID == "" || a.Price.OfferingID != offeringID || a.Capability != req.Capability || a.Endpoint != req.Endpoint ||
		a.CredentialScope == "" || a.UpstreamModel == "" || len(a.Catalog) == 0 || len(a.Constraints) == 0 ||
		(req.CredentialScope != "" && req.CredentialScope != a.CredentialScope) || a.PriceSource.PriceMultiplier == "" ||
		!models.SupportsDispatchBilling(req.Capability, a.Price.Rule.Unit, true) {
		return ErrAdmission
	}
	if a.PriceSource.CatalogActualOnly != nil && (!a.CurrentConfiguration || !a.PriceSource.UsesActualCatalogBilling() ||
		a.Capability != "text" || a.Price.Rule.Unit != pricing.Request || a.PriceSource.CatalogActualOnly.Scope != a.CredentialScope ||
		a.MaxPoints != "0.000000") {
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
