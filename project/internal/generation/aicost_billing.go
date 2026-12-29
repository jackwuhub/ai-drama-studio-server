package generation

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"log/slog"
	"math/big"
	"reflect"
	"strings"
	"time"

	"ai-drama-studio-server/internal/models"
	"ai-drama-studio-server/internal/pricing"
	"ai-drama-studio-server/internal/upstream"
	"ai-drama-studio-server/internal/wallet"
	"ai-drama-studio-server/internal/workermetrics"
)

// AICostBillingLedger supports only the exact original-request token ledger.
// The production port is implemented by aicosttest.Client.ReconcileBillingUsage.
type AICostBillingLedger interface {
	ReconcileBillingUsage(context.Context, string, string) (upstream.UsageSummary, error)
}

type aicostBillingTerms struct {
	CredentialRef      string
	Markup             string
	Rule               pricing.Rule // immutable sale rule derived from the operator reference and markup
	ProvisionalBlocked bool
}

// AICostCredentialReference is an internal identity binding, not an API token
// or a lookup key supplied by the requester. Never include it in diagnostics.
func AICostCredentialReference(token string) string {
	if token = strings.TrimSpace(token); token == "" {
		return ""
	}
	hash := sha256.Sum256([]byte("aicost-original-billing-v1\x00" + token))
	return hex.EncodeToString(hash[:])
}

func aicostTerms(ref, model string, source models.PriceSource, rule pricing.Rule) (*aicostBillingTerms, bool) {
	if !storeDigest.MatchString(ref) || source.Provider != "aicost" || source.ModelID != model ||
		source.BillingMode != models.BillingResponseUsage || source.Group != "" || source.PriceMultiplier != "" ||
		source.AICostBilling != nil || source.LedgerOnly || source.PlatformReferenceRule == nil || source.PlatformMarkupPercent == "" {
		return nil, false
	}
	// Re-derive the sale tariff from the saved reference, never from any
	// supplier catalog, and ensure it matches the immutable version.
	derived, err := models.PlatformReferencePriceTerms(models.CurrentConfiguration{}, *source.PlatformReferenceRule,
		source.PlatformMarkupPercent, source.SnapshotID, model, models.AICostCatalogScope)
	var sale pricing.Rule
	if err != nil || json.Unmarshal(derived.PricingRule, &sale) != nil || !reflect.DeepEqual(sale, rule) {
		return nil, false
	}
	return &aicostBillingTerms{CredentialRef: ref, Markup: source.PlatformMarkupPercent, Rule: rule}, true
}

func decodeAICostTerms(ref, model string, sourceRaw, ruleRaw json.RawMessage) *aicostBillingTerms {
	var rule pricing.Rule
	source, fullSource, valid := ledgerPriceSource(sourceRaw)
	if !valid || !storeDigest.MatchString(ref) || source.Provider != "aicost" ||
		source.ModelID != model || source.BillingMode != models.BillingResponseUsage || source.Group != "" ||
		source.PriceMultiplier != "" || source.AICostBilling != nil || source.LedgerOnly {
		return nil
	}
	frozenRaw, err := json.Marshal(source)
	if err != nil {
		return nil
	}
	markup, ok := models.PlatformPriceMarkup(frozenRaw)
	if !ok || markup != source.PlatformMarkupPercent {
		return nil
	}
	if fullSource && json.Unmarshal(ruleRaw, &rule) == nil {
		if terms, ok := aicostTerms(ref, model, source, rule); ok {
			return terms
		}
	}
	// Original bills remain authoritative even if response pricing is invalid.
	return &aicostBillingTerms{CredentialRef: ref, Markup: markup, ProvisionalBlocked: true}
}

func (j *PostpayJob) freezeAICostBilling(ref string) error {
	if j.CredentialScope != models.AICostCatalogScope {
		return nil
	}
	if !storeDigest.MatchString(ref) {
		return ErrServiceUnavailable
	}
	var contract dispatchContract
	if !j.currentConfig || json.Unmarshal(j.constraints, &contract) != nil || !contract.PlatformOwned ||
		(contract.ChannelMapping != nil && contract.ChannelMapping.Validate() != nil) {
		return ErrAdmission
	}
	var ok bool
	j.aicostTerms, ok = aicostTerms(ref, j.UpstreamModel, j.priceSource, j.Price.Rule)
	if !ok {
		return ErrEvidence
	}
	return nil
}

func aicostProvisionalPoints(d dispatchRecord, t aicostBillingTerms, o observedGeneration) (wallet.Amount, bool) {
	if t.ProvisionalBlocked || o.UsageUnavailable || o.OperatorConfirmed {
		return wallet.Amount{}, false
	}
	switch d.Capability {
	case "text":
		if t.Rule.Unit == pricing.Token {
			if !responseTokensBillable(o, true) {
				return wallet.Amount{}, false
			}
		} else if t.Rule.Unit != pricing.Request || o.Usage != (pricing.Usage{Requests: 1}) {
			return wallet.Amount{}, false
		}
	case "image_generation", "image_edit":
		count := len(o.DirectURLs)
		if validAICostHostedGeminiReceipt(d, o) {
			count = len(o.HostedImages)
		} else if !validAICostDirectReceipt(d, o) {
			return wallet.Amount{}, false
		}
		if !(t.Rule.Unit == pricing.Image && o.Usage == (pricing.Usage{Images: uint64(count)}) ||
			t.Rule.Unit == pricing.Request && o.Usage == (pricing.Usage{Requests: 1})) {
			return wallet.Amount{}, false
		}
	case "video_generation":
		if !validAICostDirectReceipt(d, o) ||
			!(t.Rule.Unit == pricing.Second && o.Usage.Seconds != 0 && o.Usage == (pricing.Usage{Seconds: o.Usage.Seconds}) ||
				t.Rule.Unit == pricing.Request && o.Usage == (pricing.Usage{Requests: 1})) {
			return wallet.Amount{}, false
		}
	default:
		return wallet.Amount{}, false
	}
	// Use only observed traits and independently measured request material;
	// missing optional traits don't select a surcharge or fall back to guesses.
	rule, err := pricing.SelectMediaRule(t.Rule, observedPriceParameters(d.RequestParameters, &o))
	if err != nil {
		return wallet.Amount{}, false
	}
	charge, err := pricing.Calculate(rule, o.Usage)
	return charge, err == nil
}

type aicostExactBill struct {
	points                 wallet.Amount
	consume, refund, quota string // exact integer quota counts/denominator
	consumeRaw, refundRaw  string // bounded decimal projections only
	logs                   int
}

func aicostOriginalBill(t aicostBillingTerms, evidence upstream.UsageSummary) (aicostExactBill, error) {
	var bill aicostExactBill
	if evidence.USD == nil || evidence.ConsumeUSD == nil || evidence.RefundUSD == nil || evidence.QuotaPerUSD == nil ||
		evidence.QuotaPerUSD.Sign() <= 0 || evidence.QuotaPerUSD.BitLen() > 128 || evidence.LogCount <= 0 || evidence.LogCount > 10000 ||
		evidence.ConsumeUSD.Sign() < 0 || evidence.RefundUSD.Sign() < 0 || evidence.USD.Sign() < 0 ||
		new(big.Rat).Sub(evidence.ConsumeUSD, evidence.RefundUSD).Cmp(evidence.USD) != 0 {
		return bill, ErrEvidence
	}
	unit := new(big.Rat).SetInt(evidence.QuotaPerUSD)
	consume := new(big.Rat).Mul(evidence.ConsumeUSD, unit)
	refund := new(big.Rat).Mul(evidence.RefundUSD, unit)
	if !consume.IsInt() || !refund.IsInt() || consume.Num().BitLen() > 128 || refund.Num().BitLen() > 128 ||
		evidence.ConsumeUSD.Cmp(big.NewRat(100_000_000_000_000, 1)) >= 0 {
		return bill, ErrEvidence
	}
	// Explicit nominal-CNY deployment convention: one original ledger unit
	// is one base point, without an exchange rate or group multiplier.
	points, err := xiaoxiaoMarkedUpCost(evidence.USD, t.Markup)
	if err != nil {
		return bill, err
	}
	return aicostExactBill{points: points, consume: consume.Num().String(), refund: refund.Num().String(), quota: unit.Num().String(),
		consumeRaw: aicostDecimalProjection(evidence.ConsumeUSD, 12), refundRaw: aicostDecimalProjection(evidence.RefundUSD, 12), logs: evidence.LogCount}, nil
}

func aicostDecimalProjection(v *big.Rat, digits int) string {
	scale := new(big.Int).Exp(big.NewInt(10), big.NewInt(int64(digits)), nil)
	units := new(big.Int).Quo(new(big.Int).Mul(v.Num(), scale), v.Denom())
	return new(big.Rat).SetFrac(units, scale).FloatString(digits)
}

func (s *Service) startAICostBillingLanes(ctx context.Context, logger *slog.Logger, monitor *workermetrics.Reconciliation, executor *taskExecutor) billingLaneControls {
	clients, ok := s.upstreamClients(models.AICostCatalogScope)
	if !ok || clients.AICostBillingLedger == nil || clients.AICostCredentialRef == "" {
		return billingLaneControls{stop: func() {}}
	}
	ctx, cancel := context.WithCancel(ctx)
	var controls billingLaneControls
	done := make(chan struct{}, 2)
	for i, final := range []bool{false, true} {
		controls.manual[i] = make(chan time.Time, 1)
		manual := controls.manual[i]
		work := context.WithValue(ctx, billingDBSlotsKey{}, make(chan struct{}, 2))
		go func() {
			defer func() { done <- struct{}{} }()
			tick := time.NewTicker(billingInterval)
			defer tick.Stop()
			runReconciliationScheduler(work, tick.C, reconciliationScheduler{
				executor: executor, kind: taskBilling, concurrency: 2, capacity: billingBatchSize, timeout: 15 * time.Second, monitor: monitor, manual: manual,
				scan: func(ctx context.Context, cursor string) (items []pendingDispatch, err error) {
					query, cancel := context.WithTimeout(ctx, 5*time.Second)
					defer cancel()
					err = s.updateDispatch(query, func(r repository) error {
						var err error
						items, err = r.pendingAICostBills(query, cursor, clients.AICostCredentialRef, final)
						return err
					})
					return
				},
				refresh: func(ctx context.Context, item pendingDispatch) error {
					err := s.refreshAICostBilling(ctx, item, final)
					if errors.Is(err, upstream.ErrUnreconciled) || errors.Is(err, upstream.ErrUsageRateLimited) {
						return err
					}
					if err != nil && ctx.Err() == nil {
						monitor.RecordError(workermetrics.ErrorWorkerTaskFailed, time.Now())
						logger.Debug("AICost billing deferred", "job_id", item.JobID, "original_bill", final)
					}
					return err
				},
			})
		}()
	}
	controls.stop = func() { cancel(); <-done; <-done }
	return controls
}

func (s *Service) refreshAICostBilling(ctx context.Context, item pendingDispatch, final bool) error {
	d, err := s.lookup(ctx, item.UserID, "", item.JobID, false)
	if err != nil {
		return err
	}
	if d.AICostTerms == nil {
		return ErrEvidence
	}
	if !final {
		var observation observedGeneration
		if len(d.Observation) == 0 || (json.Unmarshal(d.Observation, &observation) == nil && observation.UsageUnavailable) {
			decided, err := s.decideUnbillableResponse(ctx, d)
			if err != nil || decided {
				return err
			}
		}
	}
	if !final {
		return s.updateDispatch(ctx, func(r repository) error { return r.postAICostResponse(ctx, item.UserID, d) })
	}
	if upstream.CaptureLedgerRequestID(context.Background(), []string{d.RequestID}) == "" {
		return ErrEvidence
	}
	clients, ok := s.upstreamClients(models.AICostCatalogScope)
	if !ok || clients.AICostBillingLedger == nil || clients.AICostCredentialRef != d.AICostTerms.CredentialRef {
		return ErrServiceUnavailable // Never substitute a different token after rotation.
	}
	var claimed bool
	if err := s.updateDispatch(ctx, func(r repository) error {
		var err error
		claimed, err = r.claimAICostOriginalBill(ctx, item.UserID, d)
		return err
	}); err != nil || !claimed {
		return err
	}
	evidence, err := clients.AICostBillingLedger.ReconcileBillingUsage(ctx, d.RequestID, d.Model)
	if err != nil {
		return err
	}
	bill, err := aicostOriginalBill(*d.AICostTerms, evidence)
	if err != nil {
		return err
	}
	return s.updateDispatch(ctx, func(r repository) error { return r.postAICostOriginal(ctx, item.UserID, d, bill) })
}
