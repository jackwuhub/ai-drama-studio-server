package generation

import (
	"context"
	"encoding/json"

	"ai-drama-studio-server/internal/models"
)

// RecoverXiaoxiaoTextResponse repairs an exact legacy response-priced text
// job. It does not query or submit to the provider, change the frozen tariff,
// or assert statement verification. Keep this maintenance path narrowly scoped.
func (s *Service) RecoverXiaoxiaoTextResponse(ctx context.Context, jobID string, apply bool) (string, error) {
	if s == nil || s.DB == nil || !storeUUID.MatchString(jobID) {
		return "", ErrStoreInput
	}
	var owner string
	var d dispatchRecord
	err := s.updateDispatch(ctx, func(r repository) error {
		var err error
		owner, err = r.xiaoxiaoResponseRecoveryOwner(ctx, jobID)
		if err != nil {
			return err
		}
		d, err = r.readDispatch(ctx, owner, "", jobID, false)
		return err
	})
	if err != nil {
		return "", err
	}
	if d.Scope != models.XiaoxiaoCatalogScope || d.Capability != "text" || d.XiaoxiaoTerms != nil || d.StatementConfirmed {
		return "", ErrEvidence
	}
	if d.Status == string(Succeeded) && d.BillPosted {
		return "already_posted", nil
	}
	if d.Status != string(Running) || d.BillPosted || len(d.Observation) == 0 {
		return "", ErrTransition
	}
	contract, price, err := readContract(d)
	if err != nil || contract.BillingMode != models.BillingResponseUsage || !contract.PlatformOwned {
		return "", ErrEvidence
	}
	var o observedGeneration
	if json.Unmarshal(d.Observation, &o) != nil || o.UsageUnavailable || o.OperatorConfirmed ||
		o.InputTokens == nil || o.OutputTokens == nil || *o.InputTokens < 0 || *o.OutputTokens < 0 ||
		!(matchesResponseTokenUsage(o.Usage, uint64(*o.InputTokens), uint64(*o.OutputTokens)) ||
			o.ResponseTokensMatched &&
				o.Usage.UncachedInput <= uint64(*o.InputTokens) && o.Usage.Output == uint64(*o.OutputTokens) &&
				o.Usage.CacheRead == 0 && o.Usage.CacheWrite == 0) {
		return "", ErrEvidence
	}
	if !apply {
		return "ready", nil
	}
	settled, err := s.reconcile(ctx, owner, d, o, contract, price, nil, true)
	if err != nil {
		return "", err
	}
	if settled.Status != string(Succeeded) {
		return "", ErrTransition
	}
	return "posted", nil
}
