package generation

import (
	"context"
	"encoding/json"
	"errors"
	"math/big"
	"reflect"
	"regexp"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"ai-drama-studio-server/internal/apikey"
	"ai-drama-studio-server/internal/models"
	"ai-drama-studio-server/internal/pricing"
	"ai-drama-studio-server/internal/wallet"
	"github.com/jackc/pgx/v5"
)

const SettlementPending Phase = "settlement_pending"

// PostpaySettlementRequest is internal. The caller must bind verified usage
// and a complete result to the persisted call before invoking settlement.
type PostpaySettlementRequest struct {
	UserID, JobID, CallID string
	Usage                 pricing.Usage
	Evidence              *PostpayEvidence
	observation           *observedGeneration
}

// PostpayEvidence carries optional, sanitized accounting metadata. A result
// reference must already be trusted by the caller. Source defaults to upstream_response.
type PostpayEvidence struct {
	ResultReference string
	ResultExpiresAt *time.Time
	Source          string
	UpstreamEventID string
	ConsumeRaw      string
	RefundRaw       string
}

type PostpaySettlementResult struct {
	Status                   Phase
	DuePoints, ChargedPoints wallet.Amount
	Replayed                 bool
}

var postpayRawAmount = regexp.MustCompile(`^[0-9]{1,14}(\.[0-9]{1,12})?$`)

// SettlePostpayTx runs in a caller-owned transaction. Commit any nil error,
// including SettlementPending, which freezes evidence for a later retry. Roll
// back on error. A retry must submit the same verified usage and evidence.
func (s Store) SettlePostpayTx(ctx context.Context, tx pgx.Tx, req PostpaySettlementRequest) (PostpaySettlementResult, error) {
	if tx == nil || (reflect.ValueOf(tx).Kind() == reflect.Pointer && reflect.ValueOf(tx).IsNil()) ||
		!storeUUID.MatchString(req.UserID) || !storeUUID.MatchString(req.JobID) || !storeUUID.MatchString(req.CallID) {
		return PostpaySettlementResult{}, ErrStoreInput
	}
	evidence, err := normalizePostpayEvidence(req.Evidence)
	if err != nil {
		return PostpaySettlementResult{}, err
	}
	usage, err := json.Marshal(quoteUsage(req.Usage))
	if err != nil {
		return PostpaySettlementResult{}, err
	}
	r := repository{tx: tx}
	job, err := r.lockPostpayJob(ctx, req)
	if err != nil {
		return PostpaySettlementResult{}, err
	}
	if job.priceSource.BillingMode == models.BillingXiaoxiaoStatement {
		return PostpaySettlementResult{}, ErrEvidence // Only the exact-statement worker can settle this contract.
	}
	// An earlier worker pass can post a bill before a result exists. A later
	// validated result must attach to that posting, not create another charge.
	if job.due != nil && job.callStatus != "succeeded" && (job.status == string(Running) || job.status == string(SubmitUnknown)) {
		posted, err := r.hasPostpayCharge(ctx, req)
		if err != nil {
			return PostpaySettlementResult{}, err
		}
		if posted {
			return r.finishPreviouslyBilledResult(ctx, req, job, usage, evidence)
		}
	}
	var rule pricing.Rule
	if err := json.Unmarshal(job.priceRule, &rule); err != nil || string(rule.Unit) != job.billingUnit {
		return PostpaySettlementResult{}, pricing.ErrRule
	}
	if rule.Unit == pricing.Image && (job.priceSource.PriceMultiplier == "" || job.priceSource.BillingMode == models.BillingResponseUsage) &&
		!validConfirmedImageCount(job.parameters, req.Usage.Images) {
		return PostpaySettlementResult{}, ErrEvidence
	}
	hold, err := wallet.ParseAmount(job.hold)
	if err != nil {
		return PostpaySettlementResult{}, err
	}
	var charge wallet.Amount
	if job.priceSource.BillingMode == models.BillingResponseUsage && evidence.Source != "upstream_response" {
		return PostpaySettlementResult{}, ErrEvidence
	}
	if job.priceSource.PriceMultiplier != "" && job.priceSource.BillingMode != models.BillingResponseUsage {
		charge, err = ledgerCharge(job, evidence)
	} else {
		rule, err = selectObservedPrice(rule, job.parameters, req.observation)
		if err == nil {
			charge, err = pricing.Calculate(rule, req.Usage)
		}
	}
	if err != nil {
		return PostpaySettlementResult{}, err
	}

	switch Phase(job.status) {
	case SettlementPending, Succeeded:
		if err := r.checkPostpayReplay(ctx, req, job, usage, evidence, charge); err != nil {
			return PostpaySettlementResult{}, err
		}
		if job.status == string(Succeeded) {
			return PostpaySettlementResult{Status: Succeeded, DuePoints: charge, ChargedPoints: charge, Replayed: true}, nil
		}
		if job.requestID != "" && evidence.Source == "upstream_log" {
			// A status refresh may have raced with a transition to pending.
			// Do not retry a traceable frozen charge without the worker's recheck.
			return PostpaySettlementResult{Status: SettlementPending, DuePoints: charge, Replayed: true}, nil
		}
	case Submitting, Running, SubmitUnknown:
		switch job.callStatus {
		case "submitting", "accepted", "running", "unknown":
		default:
			return PostpaySettlementResult{}, ErrTransition
		}
		if err := r.recordPostpayUsage(ctx, req, job.requestID, usage, evidence); err != nil {
			return PostpaySettlementResult{}, err
		}
	default:
		return PostpaySettlementResult{}, ErrTransition
	}

	err = postCustomerCharge(ctx, tx, req, job, hold, charge)
	if errors.Is(err, apikey.ErrLimit) {
		if job.status == string(SettlementPending) {
			return PostpaySettlementResult{Status: SettlementPending, DuePoints: charge, Replayed: true}, nil
		}
		if err := r.finishPostpayJob(ctx, req.JobID, SettlementPending, charge, evidence); err != nil {
			return PostpaySettlementResult{}, err
		}
		return PostpaySettlementResult{Status: SettlementPending, DuePoints: charge}, nil
	}
	if err != nil {
		return PostpaySettlementResult{}, err
	}
	if err := r.setPostpayUsageCharge(ctx, req, charge); err != nil {
		return PostpaySettlementResult{}, err
	}
	if err := r.finishPostpayJob(ctx, req.JobID, Succeeded, charge, evidence); err != nil {
		return PostpaySettlementResult{}, err
	}
	return PostpaySettlementResult{Status: Succeeded, DuePoints: charge, ChargedPoints: charge}, nil
}

func validConfirmedImageCount(parameters []byte, images uint64) bool {
	var fields struct {
		Count *uint64 `json:"count"`
	}
	if json.Unmarshal(parameters, &fields) != nil {
		return false
	}
	limit := uint64(1)
	if fields.Count != nil {
		limit = *fields.Count
	}
	return images > 0 && images <= limit && limit <= 16
}

func postCustomerCharge(ctx context.Context, tx pgx.Tx, req PostpaySettlementRequest, job postpayJob, hold, charge wallet.Amount) error {
	var chargeKey func() error
	if job.keyID != "" {
		chargeKey = func() error { return apikey.ChargePostpayTx(ctx, tx, req.UserID, job.keyID, charge) }
	}
	// Admission gates new requests. A verified charge for an admitted job is
	// posted even when the available wallet balance has since fallen below it.
	return wallet.SettleHeldPostpayTx(ctx, tx, req.UserID, req.JobID, hold, charge, chargeKey)
}

func ledgerCharge(job postpayJob, evidence PostpayEvidence) (wallet.Amount, error) {
	if evidence.Source != "upstream_log" || job.requestID == "" || evidence.UpstreamEventID != job.requestID {
		return wallet.Amount{}, ErrEvidence
	}
	billing := job.priceSource.AICostBilling
	if billing == nil || (len(billing.ChannelMarkups) > 0 && job.executionGroup == "") {
		return wallet.Amount{}, pricing.ErrRule
	}
	multiplier, err := billing.MarkupMultiplier(job.executionGroup, job.priceSource.PriceMultiplier)
	pointsPerUSD, rateOK := new(big.Rat).SetString(billing.PointsPerUSD)
	if err != nil || !rateOK || pointsPerUSD.Sign() <= 0 {
		return wallet.Amount{}, pricing.ErrRule
	}
	points := netUpstreamAmount(evidence)
	if points.Sign() < 0 {
		return wallet.Amount{}, ErrEvidence
	}
	points.Mul(points, multiplier).Mul(points, pointsPerUSD)
	// Convert to integer micropoints once, without rounding the USD or rates.
	points.Mul(points, big.NewRat(1_000_000, 1))
	micropoints := new(big.Int).Quo(points.Num(), points.Denom())
	return wallet.ParseAmount(new(big.Rat).SetFrac(micropoints, big.NewInt(1_000_000)).FloatString(6))
}

// netUpstreamAmount accepts only amounts already checked by the evidence verifier.
func netUpstreamAmount(e PostpayEvidence) *big.Rat {
	consume, _ := new(big.Rat).SetString(e.ConsumeRaw)
	refund, _ := new(big.Rat).SetString(e.RefundRaw)
	return consume.Sub(consume, refund)
}

func normalizePostpayEvidence(in *PostpayEvidence) (PostpayEvidence, error) {
	var e PostpayEvidence
	if in != nil {
		e = *in
	}
	if e.Source == "" {
		e.Source = "upstream_response"
	}
	if (e.Source != "upstream_response" && e.Source != "upstream_log") ||
		!validPostpayText(e.UpstreamEventID, 240) || !validPostpayText(e.ResultReference, 8192) ||
		(e.ResultExpiresAt != nil && (e.ResultReference == "" || e.ResultExpiresAt.IsZero())) {
		return e, ErrEvidence
	}
	if e.ConsumeRaw == "" {
		e.ConsumeRaw = "0"
	}
	if e.RefundRaw == "" {
		e.RefundRaw = "0"
	}
	if !postpayRawAmount.MatchString(e.ConsumeRaw) || !postpayRawAmount.MatchString(e.RefundRaw) {
		return e, ErrEvidence
	}
	return e, nil
}

func validPostpayText(s string, maxBytes int) bool {
	return len(s) <= maxBytes && utf8.ValidString(s) && strings.TrimSpace(s) == s && strings.IndexFunc(s, unicode.IsControl) == -1
}
