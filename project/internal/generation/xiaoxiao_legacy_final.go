package generation

import (
	"context"
	"errors"

	"github.com/jackc/pgx/v5"
)

// FinalizeAuditedXiaoxiaoLegacyText settles an exact, previously audited legacy
// order. The original call's terms remain untouched; the approved conversion
// is recorded in new immutable statement evidence and a separate audit event.
func (s *Service) FinalizeAuditedXiaoxiaoLegacyText(ctx context.Context, jobID string, factor uint64, panel XiaoxiaoStatementReader, apply bool) (string, error) {
	if s == nil || s.DB == nil || !storeUUID.MatchString(jobID) || panel == nil || !(xiaoxiaoStatementTerms{QuotaPerCNY: factor, Markup: "0"}).valid() {
		return "", ErrStoreInput
	}
	var d dispatchRecord
	var audited legacyXiaoxiaoAudit
	err := s.updateDispatch(ctx, func(r repository) error {
		var err error
		d, audited, err = r.readLegacyXiaoxiaoAudit(ctx, jobID)
		return err
	})
	if errors.Is(err, pgx.ErrNoRows) {
		return "ineligible", nil
	}
	if err != nil {
		return "", err
	}
	if audited.factor != int64(factor) {
		return "", ErrEvidence
	}
	if err = s.xiaoxiaoStatus.verify(ctx, panel, factor); err != nil {
		return "", err
	}
	e, err := panel.BillingConsumption(ctx, d.RequestID, d.Model)
	if err != nil {
		return "", err
	}
	if !verifiesXiaoxiaoStatement(d, e) || audited.log != e.LogID || audited.consume != e.ConsumeQuota || audited.refund != e.RefundQuota {
		return "", ErrEvidence
	}
	var result string
	err = s.updateDispatch(ctx, func(r repository) error {
		var err error
		result, err = r.finalizeLegacyXiaoxiaoText(ctx, audited.owner, d, e, factor, apply)
		return err
	})
	return result, err
}
