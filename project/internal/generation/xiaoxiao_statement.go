package generation

import (
	"context"
	"encoding/json"
	"errors"
	"math"
	"math/big"
	"regexp"
	"strings"
	"sync"
	"time"

	"ai-drama-studio-server/internal/models"
	"ai-drama-studio-server/internal/pricing"
	"ai-drama-studio-server/internal/upstream"
	"ai-drama-studio-server/internal/wallet"
	"ai-drama-studio-server/internal/xiaoxiao"
)

type xiaoxiaoStatementTerms struct {
	QuotaPerCNY           uint64 `json:"quota_per_cny"`
	Markup                string `json:"markup_percent"`
	ConfiguredProvisional bool   `json:"configured_provisional,omitempty"`
	ProvisionalBlocked    bool   `json:"-"`
}

var xiaoxiaoStatementPercent = regexp.MustCompile(`^(0|[1-9][0-9]{0,4})(\.[0-9]{1,6})?$`)

func (t xiaoxiaoStatementTerms) valid() bool {
	if t.QuotaPerCNY == 0 || t.QuotaPerCNY > math.MaxInt64 || !xiaoxiaoStatementPercent.MatchString(t.Markup) {
		return false
	}
	p, ok := new(big.Rat).SetString(t.Markup)
	return ok && p.Cmp(big.NewRat(10000, 1)) <= 0
}

func (j *PostpayJob) freezeXiaoxiaoStatement(quotaPerCNY uint64) error {
	markup, ok := j.priceSource.XiaoxiaoStatementPercent()
	if !j.currentConfig || !ok || j.Price.ID == "" || j.Price.ID == j.activationID {
		return ErrAdmission // A legacy price must not admit new statement work.
	}
	terms := xiaoxiaoStatementTerms{QuotaPerCNY: quotaPerCNY, Markup: markup, ConfiguredProvisional: j.priceSource.PlatformConfiguredSettlement}
	if !terms.valid() {
		return ErrServiceUnavailable // No trusted settlement exit configured.
	}
	j.xiaoxiaoTerms = &terms
	return nil
}

func xiaoxiaoStatementCost(t xiaoxiaoStatementTerms, quota int64) (wallet.Amount, error) {
	if !t.valid() || quota < 0 {
		return wallet.Amount{}, ErrEvidence
	}
	return xiaoxiaoMarkedUpCost(big.NewRat(quota, int64(t.QuotaPerCNY)), t.Markup)
}

func xiaoxiaoMarkedUpCost(base *big.Rat, percent string) (wallet.Amount, error) {
	markup, ok := new(big.Rat).SetString(percent)
	if !ok || markup.Sign() < 0 || base.Sign() < 0 {
		return wallet.Amount{}, ErrEvidence
	}
	multiplier := new(big.Rat).Add(new(big.Rat).Quo(markup, big.NewRat(100, 1)), big.NewRat(1, 1))
	points := new(big.Rat).Mul(base, multiplier)
	// Platform conversion is 1 CNY = 1 base point. Truncate once at the
	// final micropoint boundary. Never round the provider cost beforehand.
	points.Mul(points, big.NewRat(1_000_000, 1))
	micro := new(big.Int).Quo(points.Num(), points.Denom())
	return wallet.ParseAmount(new(big.Rat).SetFrac(micro, big.NewInt(1_000_000)).FloatString(6))
}

func xiaoxiaoProvisionalCost(d dispatchRecord, rule pricing.Rule, o observedGeneration, source models.PriceSource) (wallet.Amount, bool) {
	if source.PlatformConfiguredSettlement {
		if o.UsageUnavailable || o.OperatorConfirmed {
			return wallet.Amount{}, false
		}
		var contract dispatchContract
		if d.Capability == "video_generation" && json.Unmarshal(d.Constraints, &contract) == nil && platformOwnedXiaoxiaoVideo(d, contract) {
			if rule.Unit != contract.ResponseUnit {
				return wallet.Amount{}, false
			}
			if !verifiedPlatformXiaoxiaoVideoUsage(d, rule.Unit, o) {
				// Retain already hosted observations from before the completion
				// marker was written, but never trust a bare task acknowledgement.
				if o.VideoCompletionVerified || o.VideoCachePending || o.HostedURL == "" || o.HostedExpires == nil ||
					d.TaskID == "" || o.Reference != "xiaoxiao-video:"+d.TaskID {
					return wallet.Amount{}, false
				}
			}
		}
		switch rule.Unit {
		case pricing.Token:
			if d.Capability != "text" || !responseTokensBillable(o, true) {
				return wallet.Amount{}, false
			}
		case pricing.Second:
			if d.Capability != "video_generation" || o.Usage.Seconds == 0 ||
				o.Usage != (pricing.Usage{Seconds: o.Usage.Seconds}) ||
				d.TaskID == "" || o.Reference != "xiaoxiao-video:"+d.TaskID {
				return wallet.Amount{}, false
			}
		case pricing.Request, pricing.Image:
			switch d.Capability {
			case "image_generation", "image_edit":
				// The response validation precedes caching; an independently
				// retryable cache operation is not part of the usage evidence.
				pending := o.ImageCachePending && len(o.ImageSources) > 0
				validUsage := rule.Unit == pricing.Request && o.Usage == (pricing.Usage{Requests: 1}) ||
					rule.Unit == pricing.Image && o.Usage.Images > 0 && o.Usage == (pricing.Usage{Images: o.Usage.Images})
				if !validUsage || o.Reference == "" && !o.InlineResponse && !pending {
					return wallet.Amount{}, false
				}
			case "video_generation":
				if rule.Unit != pricing.Request || d.TaskID == "" || o.Usage != (pricing.Usage{Requests: 1}) {
					return wallet.Amount{}, false
				}
			case "text":
				if rule.Unit != pricing.Request || o.Usage != (pricing.Usage{Requests: 1}) {
					return wallet.Amount{}, false
				}
			default:
				return wallet.Amount{}, false
			}
		default:
			return wallet.Amount{}, false
		}
		selected, err := selectObservedPrice(rule, d.RequestParameters, &o)
		if err != nil {
			return wallet.Amount{}, false
		}
		amount, err := pricing.Calculate(selected, o.Usage)
		return amount, err == nil
	}
	if len(source.XiaoxiaoCatalogVideoTariffs) != 0 {
		// A scalar reserve is not an observed composite charge. Wait for the
		// original supplier statement, including any reference surcharge.
		return wallet.Amount{}, false
	}
	if o.UsageUnavailable || o.OperatorConfirmed {
		return wallet.Amount{}, false
	}
	protocol := models.XiaoxiaoStatementExecutionProtocol(d.Model, d.Capability, d.Catalog)
	if protocol == "" {
		protocol = models.XiaoxiaoExecutionProtocol(d.Model, d.Capability, d.Catalog)
	}
	selected, err := selectObservedPrice(rule, d.RequestParameters, &o)
	if err != nil {
		return wallet.Amount{}, false
	}
	rule = selected
	switch rule.Unit {
	case pricing.Image:
		if (d.Capability != "image_generation" && d.Capability != "image_edit") || o.Usage.Images == 0 || o.Usage != (pricing.Usage{Images: o.Usage.Images}) {
			return wallet.Amount{}, false
		}
	case pricing.Request:
		switch d.Capability {
		case "video_generation":
			if o.Usage != (pricing.Usage{Requests: 1}) || o.RequestedSeconds == 0 ||
				d.TaskID == "" || o.Reference != "xiaoxiao-video:"+d.TaskID {
				return wallet.Amount{}, false
			}
		case "image_generation", "image_edit":
			if d.TaskID != "" || !models.XiaoxiaoConfirmedImageReservation(d.Model, d.Capability, d.Catalog) ||
				(protocol != "openai_images" && protocol != "openai_image_edit") ||
				o.Usage != (pricing.Usage{Requests: 1}) || o.ResultWidth == 0 || o.ResultHeight == 0 ||
				(o.Reference == "" && !o.InlineResponse) {
				return wallet.Amount{}, false
			}
		default:
			return wallet.Amount{}, false
		}
	case pricing.Token:
		if tiers := source.XiaoxiaoCatalogTokenTiers; tiers != nil {
			if d.Capability != "text" || !responseTokensBillable(o, true) || tiers.InputThreshold == 0 {
				return wallet.Amount{}, false
			}
			var input uint64
			if o.TokenTierInput != nil {
				input = *o.TokenTierInput
			} else if !o.ResponseTokensMatched {
				input = uint64(*o.InputTokens)
			} else {
				return wallet.Amount{}, false // No verified input on which to choose a tier.
			}
			tier := tiers.Base
			if input > tiers.InputThreshold {
				tier = tiers.Long
			}
			base := new(big.Rat)
			for _, part := range []struct {
				count uint64
				rate  string
			}{
				{o.Usage.UncachedInput, tier.Input}, {o.Usage.Output, tier.Output},
				{o.Usage.CacheRead, tier.CacheRead}, {o.Usage.CacheWrite, tier.CacheWrite},
			} {
				if part.count == 0 || part.rate == "" {
					continue
				}
				rate, ok := new(big.Rat).SetString(part.rate)
				if !ok || rate.Sign() < 0 {
					return wallet.Amount{}, false
				}
				base.Add(base, new(big.Rat).Mul(rate, new(big.Rat).SetInt(new(big.Int).SetUint64(part.count))))
			}
			base.Quo(base, big.NewRat(1000000, 1))
			amount, err := xiaoxiaoMarkedUpCost(base, source.XiaoxiaoStatementMarkup)
			return amount, err == nil
		}
		// A two-rate rule can also be the *display-only* floor of a tiered
		// model. Require an exact frozen plain-token receipt, not just rates.
		if d.Capability != "text" || len(d.Catalog) == 0 || protocol != "openai_chat" ||
			!responseTokensBillable(o, true) ||
			(rule.IsTwoRateToken() && (o.Usage.CacheRead != 0 || o.Usage.CacheWrite != 0)) {
			return wallet.Amount{}, false
		}
	case pricing.Second:
		if d.Capability != "video_generation" || o.Usage.Seconds == 0 || o.Usage != (pricing.Usage{Seconds: o.Usage.Seconds}) ||
			d.TaskID == "" || o.Reference != "xiaoxiao-video:"+d.TaskID {
			return wallet.Amount{}, false
		}
		if len(source.XiaoxiaoCatalogVideoRates) > 0 {
			// The scalar rate is the admission ceiling. Only an observed
			// provider tier can select a provisional resolution rate.
			if o.ResultResolution == "" {
				return wallet.Amount{}, false
			}
			rate := ""
			for resolution, candidate := range source.XiaoxiaoCatalogVideoRates {
				if strings.EqualFold(resolution, o.ResultResolution) {
					rate = candidate
					break
				}
			}
			if _, err := pricing.Calculate(pricing.Rule{Unit: pricing.Second, PerSecond: rate}, pricing.Usage{}); err != nil {
				return wallet.Amount{}, false
			}
			base, ok := new(big.Rat).SetString(rate)
			if !ok {
				return wallet.Amount{}, false
			}
			base.Mul(base, new(big.Rat).SetInt(new(big.Int).SetUint64(o.Usage.Seconds)))
			amount, err := xiaoxiaoMarkedUpCost(base, source.XiaoxiaoStatementMarkup)
			return amount, err == nil
		}
	default:
		return wallet.Amount{}, false // No local tier selection, even with token counts.
	}
	amount, err := pricing.Calculate(rule, o.Usage)
	return amount, err == nil
}

type xiaoxiaoStatusCache struct {
	mu        sync.Mutex
	refresh   bool
	checkedAt time.Time
	factor    uint64
}

func (c *xiaoxiaoStatusCache) verify(ctx context.Context, panel XiaoxiaoStatementReader, expected uint64) error {
	c.mu.Lock()
	if time.Since(c.checkedAt) < 30*time.Second {
		ok := expected > 0 && c.factor == expected
		c.mu.Unlock()
		if !ok {
			return ErrEvidence
		}
		return nil
	}
	if c.refresh {
		c.mu.Unlock()
		return ErrReconciliation
	}
	c.refresh = true
	c.mu.Unlock()
	status, err := panel.BillingStatus(ctx)
	c.mu.Lock()
	c.refresh = false
	if err == nil {
		c.checkedAt = time.Now()
		c.factor, _ = status.CNYQuotaFactor()
	}
	matched := err == nil && expected > 0 && c.factor == expected
	c.mu.Unlock()
	if !matched {
		return errors.Join(ErrEvidence, err)
	}
	return nil
}

func verifiesXiaoxiaoStatement(d dispatchRecord, e xiaoxiao.BillingEvidence) bool {
	// The request ID binds the statement. Model, task and usage are the
	// provider's billed facts and may differ from the original request.
	return e.Source == xiaoxiao.BillingEvidenceLog && e.LogType == 2 && e.LogID > 0 &&
		e.Quota >= 0 && e.RefundQuota >= 0 && e.ConsumeQuota >= e.RefundQuota &&
		e.ConsumeQuota-e.RefundQuota == e.Quota && e.ModelName != "" &&
		d.RequestID != "" && e.RequestID == d.RequestID
}

// A billed request can also carry the original media task ID. Only bind it
// when the request and model match the admitted call exactly.
func associatedXiaoxiaoTask(d dispatchRecord, e xiaoxiao.BillingEvidence) string {
	if !isGeneratedMedia(d.Capability) || d.TaskID != "" || len(d.Observation) != 0 ||
		(d.Status != string(Running) && d.Status != string(SubmitUnknown)) ||
		!verifiesXiaoxiaoStatement(d, e) || e.ModelName != d.Model {
		return ""
	}
	return (upstream.UsageSummary{TaskID: e.TaskID}).AssociatedTaskID(d.RequestID)
}

func (s *Service) postXiaoxiaoResponse(ctx context.Context, owner string, d dispatchRecord) error {
	if len(d.Observation) == 0 || d.BillPosted || d.StatementConfirmed {
		return nil
	}
	var decision billingDecision
	err := s.updateDispatch(ctx, func(r repository) error {
		var err error
		decision, err = r.postXiaoxiaoProvisional(ctx, owner, d)
		return err
	})
	logBillingDecision(ctx, "generation provisional billing decision", d, decision)
	return err
}

func (s *Service) reconcileXiaoxiaoStatement(ctx context.Context, owner string, d dispatchRecord, t xiaoxiaoStatementTerms, clients UpstreamClients) error {
	if !t.valid() || (d.Status != string(SettlementPending) && d.Status != string(Running) && d.Status != string(SubmitUnknown) && d.Status != string(Failed) && d.Status != string(Succeeded)) {
		return ErrEvidence
	}
	var claimed, confirmed bool
	if err := s.updateDispatch(ctx, func(r repository) error {
		var err error
		claimed, confirmed, err = r.claimXiaoxiaoStatement(ctx, owner, d)
		return err
	}); err != nil || !claimed {
		return err
	}
	var evidence *xiaoxiao.BillingEvidence
	if !confirmed {
		panel := clients.XiaoxiaoStatement
		if panel == nil {
			return ErrEvidence
		}
		query, cancel := context.WithTimeout(ctx, 3*time.Second)
		var exact xiaoxiao.BillingEvidence
		var err error
		if d.RequestID == "" {
			// Resolve only an exact task/model match from the consumption log.
			if reader, ok := panel.(interface {
				BillingConsumptionForTask(context.Context, string, string) (xiaoxiao.BillingEvidence, error)
			}); ok && d.TaskID != "" {
				err = s.xiaoxiaoStatus.verify(query, panel, t.QuotaPerCNY)
				if err == nil {
					exact, err = reader.BillingConsumptionForTask(query, d.TaskID, d.Model)
				}
				candidate := d
				candidate.RequestID = exact.RequestID
				if err == nil && exact.TaskID == d.TaskID && verifiesXiaoxiaoStatement(candidate, exact) {
					err = s.updateDispatch(ctx, func(r repository) error {
						return r.bindXiaoxiaoStatementRequest(ctx, owner, d, exact.RequestID)
					})
					if err == nil {
						d.RequestID = exact.RequestID
					}
				}
			}
			if d.RequestID == "" {
				err = errors.Join(ErrEvidence, err)
			}
		} else {
			err = s.xiaoxiaoStatus.verify(query, panel, t.QuotaPerCNY)
			if err == nil {
				exact, err = panel.BillingConsumption(query, d.RequestID, d.Model)
			}
		}
		cancel()
		if err != nil || !verifiesXiaoxiaoStatement(d, exact) {
			return errors.Join(ErrEvidence, err)
		}
		if task := associatedXiaoxiaoTask(d, exact); task != "" {
			call := unconfirmedLedgerCall{job: d.JobID, owner: owner, call: d.CallID, request: d.RequestID}
			var bound bool
			err := s.updateDispatch(ctx, func(r repository) error {
				var err error
				bound, err = r.recordLedgerTask(ctx, call, d, task)
				return err
			})
			if err != nil {
				return err
			}
			if !bound {
				return ErrReconciliation // The next pass reloads the current task.
			}
			d.TaskID = task
		}
		evidence = &exact
	}
	err := s.updateDispatch(ctx, func(r repository) error {
		return r.applyXiaoxiaoStatement(ctx, owner, d, t, evidence)
	})
	if err != nil {
		logBillingDecision(ctx, "generation statement billing decision", d, billingDecision{Reason: billingFailureReason(err)})
		return err
	}
	s.logConfirmedXiaoxiaoCharge(ctx, owner, d)
	return nil
}
