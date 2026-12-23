package generation

import (
	"context"
	"errors"
	"log/slog"
	"math/big"
	"time"

	"ai-drama-studio-server/internal/aicosttest"
	"ai-drama-studio-server/internal/models"
	"ai-drama-studio-server/internal/wallet"
)

const settledLedgerInterval = 45 * time.Second

// The audit lane only polls the credential-scoped ledger. It never submits a
// generation or uses a billing response as a substitute for supplier records.
func (s *Service) runSettledLedgerRechecks(ctx context.Context, logger *slog.Logger) {
	ticker := time.NewTicker(settledLedgerInterval)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			work, cancel := context.WithTimeout(ctx, 15*time.Second)
			err := s.recheckSettledLedger(work)
			cancel()
			if err != nil && ctx.Err() == nil && !errors.Is(err, aicosttest.ErrUnreconciled) &&
				!errors.Is(err, aicosttest.ErrUsageRateLimited) && !errors.Is(err, ErrEvidence) {
				logger.Warn("settled AICost ledger recheck deferred")
			}
		}
	}
}

func (s *Service) recheckSettledLedger(ctx context.Context) error {
	if s == nil || !s.EnableSettledLedgerAdjustments || s.DB == nil {
		return nil
	}
	var claim settledLedgerClaim
	err := s.updateDispatch(ctx, func(r repository) error {
		var err error
		claim, err = r.claimSettledLedgerRecheck(ctx)
		return err
	})
	if err != nil || claim.call == "" {
		return err
	}
	d, err := s.lookup(ctx, claim.owner, "", claim.job, false)
	if err != nil {
		return err
	}
	if !matchesSettledLedgerDispatch(claim, d) {
		return ErrEvidence
	}
	contract, _, err := readContract(d)
	if err != nil {
		return ErrEvidence
	}
	usage, err := s.readOriginalLedger(ctx, d)
	if err != nil {
		return err
	}
	bill, err := verifySettledLedgerBill(claim.request, contract.Billing.QuotaPerUSD, usage)
	if err != nil {
		return err
	}
	return s.updateDispatch(ctx, func(r repository) error {
		return r.applySettledLedgerBill(ctx, claim, contract.Billing.Group, bill)
	})
}

func matchesSettledLedgerDispatch(c settledLedgerClaim, d dispatchRecord) bool {
	return c.call != "" && c.request != "" && c.model != "" && c.scope != "" &&
		c.call == d.CallID && c.request == d.RequestID && c.model == d.Model && c.scope == d.Scope &&
		d.Status == string(Succeeded) && d.BillPosted && (d.LedgerPriced || d.BillingMode == models.BillingResponseUsage)
}

type settledLedgerBill struct {
	evidence PostpayEvidence
	quota    uint64
	min, max int64
	count    int
	digest   string
	summary  aicosttest.UsageSummary
}

func verifySettledLedgerBill(request string, quota uint64, usage aicosttest.UsageSummary) (settledLedgerBill, error) {
	consume, refund, ok := verifiedLedgerBill(usage, quota)
	if request == "" || !validPostpayText(request, 240) || !ok || usage.MinLogID <= 0 || usage.MaxLogID < usage.MinLogID ||
		int64(usage.LogCount-1) > usage.MaxLogID-usage.MinLogID {
		return settledLedgerBill{}, ErrEvidence
	}
	digest := usage.LedgerPrefix(usage.MaxLogID)
	if digest == "" {
		return settledLedgerBill{}, ErrEvidence
	}
	e := PostpayEvidence{Source: "upstream_log", UpstreamEventID: request, ConsumeRaw: consume, RefundRaw: refund}
	return settledLedgerBill{evidence: e, quota: quota, min: usage.MinLogID, max: usage.MaxLogID, count: usage.LogCount, digest: digest, summary: usage}, nil
}

func settledLedgerPrice(job postpayJob, b settledLedgerBill) (wallet.Amount, error) {
	terms := job.priceSource.AICostBilling
	if job.priceSource.Provider != "aicost" ||
		job.priceSource.PriceMultiplier == "" || job.executionGroup == "" || terms == nil || terms.QuotaPerUSD != b.quota {
		return wallet.Amount{}, ErrEvidence
	}
	// Same-currency RMB/points only. Historical frozen FX-like pricing is not
	// silently reinterpreted as current 1:1 pricing and is not adjusted here.
	rate, ok := new(big.Rat).SetString(terms.PointsPerUSD)
	if !ok || rate.Cmp(big.NewRat(1, 1)) != 0 {
		return wallet.Amount{}, ErrEvidence
	}
	return ledgerCharge(job, b.evidence)
}

// Reviewed bills are append-only snapshots. A stale, shortened, rewritten or
// differently paginated ledger must never reverse an already posted correction.
func settledLedgerAdvances(b settledLedgerBill, prior settledLedgerBill) bool {
	cmp := func(a, b string) int {
		x, _ := new(big.Rat).SetString(a)
		y, _ := new(big.Rat).SetString(b)
		return x.Cmp(y)
	}
	if cmp(b.evidence.ConsumeRaw, prior.evidence.ConsumeRaw) < 0 || cmp(b.evidence.RefundRaw, prior.evidence.RefundRaw) < 0 {
		return false
	}
	if prior.max == 0 {
		c, _ := new(big.Rat).SetString(prior.evidence.ConsumeRaw)
		r, _ := new(big.Rat).SetString(prior.evidence.RefundRaw)
		return b.summary.ContainsLedgerBaseline(c, r)
	}
	return b.min == prior.min && b.max > prior.max && b.count > prior.count && b.summary.LedgerPrefix(prior.max) == prior.digest
}
