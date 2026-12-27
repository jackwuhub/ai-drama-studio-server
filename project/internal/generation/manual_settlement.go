package generation

import (
	"context"
	"encoding/json"
	"strings"

	"ai-drama-studio-server/internal/auth"
	"ai-drama-studio-server/internal/models"
)

// ManuallySettle records operator-confirmed completion and verified charges.
// It cannot attach a new request ID or manufacture downloadable content.
func (s *Service) ManuallySettle(ctx context.Context, actor auth.Principal, id, requestID, consume, refund, reason string) (Phase, error) {
	if actor.Domain != auth.Operator || !storeUUID.MatchString(actor.ID) {
		return "", auth.ErrUnauthorized
	}
	reason = strings.TrimSpace(reason)
	if !storeUUID.MatchString(id) || requestID == "" || !validPostpayText(requestID, 240) || !postpayRawAmount.MatchString(consume) || !postpayRawAmount.MatchString(refund) || reason == "" || !validPostpayText(reason, 1024) {
		return "", ErrStoreInput
	}
	e := PostpayEvidence{Source: "upstream_log", UpstreamEventID: requestID, ConsumeRaw: consume, RefundRaw: refund}
	if netUpstreamAmount(e).Sign() < 0 {
		return "", ErrStoreInput
	}
	if s == nil || s.DB == nil {
		return "", ErrServiceUnavailable
	}
	var status Phase
	err := s.updateDispatch(ctx, func(r repository) error {
		owner, err := r.manualSettlementOwner(ctx, id)
		if err != nil {
			return err
		}
		d, err := r.readDispatch(ctx, owner, "", id, false)
		if err != nil {
			return err
		}
		if d.XiaoxiaoTerms != nil || d.Scope == models.AICostCatalogScope {
			return ErrEvidence
		}
		req := PostpaySettlementRequest{UserID: owner, JobID: id, CallID: d.CallID, Evidence: &e}
		locked, err := r.lockPostpayJob(ctx, req)
		if err != nil {
			return err
		}
		if locked.status != d.Status || (d.Status != string(Running) && d.Status != string(SubmitUnknown) && d.Status != string(SettlementPending)) ||
			d.RequestID != requestID || locked.requestID != requestID {
			return ErrTransition
		}
		posted, err := r.hasPostpayCharge(ctx, req)
		if err != nil {
			return err
		}
		// The worker can save an observation without changing the job status.
		// Read again under the job and call locks before deciding it is missing.
		d, err = r.readDispatch(ctx, owner, "", id, false)
		if err != nil {
			return err
		}
		observation, err := manualSettlementObservation(d)
		if err != nil {
			return err
		}
		if observation != nil && !d.LedgerPriced {
			_, price, err := readContract(d)
			if err != nil {
				return err
			}
			expected, err := price.CalculateUSD(observation.Usage)
			if observation.UsageUnavailable || err != nil || expected.Cmp(netUpstreamAmount(e)) != 0 {
				return ErrEvidence
			}
		}
		if observation == nil {
			if isGeneratedMedia(d.Capability) || posted || locked.callStatus != "unknown" || (netUpstreamAmount(e).Sign() == 0 && locked.due == nil) {
				return ErrTransition // Use the audited close path instead of inventing a zero bill.
			}
			if err := r.applyUnconfirmedVerifiedBill(ctx, req, locked, e); err != nil {
				return err
			}
			status = Phase(d.Status)
			return r.auditManualSettlement(ctx, id, actor.ID, reason, e, status)
		}
		if posted {
			return ErrTransition
		}
		if d.Status == string(SettlementPending) {
			_, price, err := readContract(d)
			if err != nil {
				return err
			}
			if err := r.recheckPendingBill(ctx, req, locked, d, price, e); err != nil {
				return err
			}
			status, err = r.manualSettlementJobStatus(ctx, id)
			if err != nil {
				return err
			}
			return r.auditManualSettlement(ctx, id, actor.ID, reason, e, status)
		}
		e.ResultReference, e.ResultExpiresAt = observation.Reference, observation.Expires
		req.Usage = observation.Usage
		settled, err := (Store{}).SettlePostpayTx(ctx, r.tx, req)
		if err != nil {
			return err
		}
		status = settled.Status
		return r.auditManualSettlement(ctx, id, actor.ID, reason, e, status)
	})
	return status, err
}

func manualSettlementObservation(d dispatchRecord) (*observedGeneration, error) {
	if len(d.Observation) != 0 {
		var observation *observedGeneration
		if json.Unmarshal(d.Observation, &observation) != nil || observation == nil {
			return nil, ErrEvidence
		}
		if !observation.OperatorConfirmed {
			return observation, nil
		}
	}
	if d.Status != string(SubmitUnknown) || !d.LedgerPriced {
		return nil, ErrEvidence
	}
	return nil, nil // The evidence authorizes billing, not content or usage.
}
