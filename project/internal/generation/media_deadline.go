package generation

import (
	"context"
	"log/slog"
	"strings"
	"time"

	"ai-drama-studio-server/internal/workermetrics"
)

const mediaDeliveryUnconfirmedCode = "MEDIA_DELIVERY_UNCONFIRMED"

func activeVideoUpstream(state string) bool {
	switch strings.ToLower(state) {
	case "queued", "submitted", "pending", "processing", "running", "in_progress", "not_start":
		return true
	}
	return false
}

func (s *Service) recordLongVideoPoll(ctx context.Context, d dispatchRecord, active bool) {
	if !d.LongVideoPoll || len(d.Observation) != 0 || (active && d.Status != "submit_unknown") {
		return
	}
	_ = s.updateDispatch(ctx, func(r repository) error { return r.recordLongVideoPollState(ctx, d, active) })
}

func (s *Service) finalizeMediaDeadline(ctx context.Context, logger *slog.Logger, item pendingDispatch, monitors ...*workermetrics.Reconciliation) {
	// Try to recover a missing task ID before the no-ID deadline. A recovered
	// task is picked up by the normal delivery worker, not closed by this lane.
	check, stopCheck := context.WithTimeout(ctx, 9*time.Second)
	d, err := s.lookup(check, item.UserID, "", item.JobID, false)
	var evidence *PostpayEvidence
	if err == nil {
		if d.Capability == "video_generation" && d.TaskID != "" && d.Status != string(Failed) {
			stopCheck()
			return // A recovered video ID moves the row to normal/backed-off delivery polling.
		}
		if d.TaskID != "" && d.Status != string(Failed) {
			stopCheck()
			return
		}
		if d.RequestID != "" {
			if contract, _, err := readContract(d); err == nil {
				if usage, err := s.readOriginalLedger(check, d); err == nil {
					if consume, refund, ok := verifiedLedgerBill(usage, contract.Billing.QuotaPerUSD); ok {
						evidence = &PostpayEvidence{Source: "upstream_log", UpstreamEventID: d.RequestID, ConsumeRaw: consume, RefundRaw: refund}
						call := unconfirmedLedgerCall{job: d.JobID, call: d.CallID, owner: item.UserID, request: d.RequestID}
						recovered, err := s.recoverLedgerTask(check, call, d, usage)
						if err != nil {
							logger.Warn("media deadline task recovery deferred", "job_id", item.JobID)
						} else if recovered {
							stopCheck()
							return
						}
					}
				}
			}
		}
	}
	stopCheck()
	finalize, cancel := context.WithTimeout(ctx, 4*time.Second)
	defer cancel()
	var code string
	if err := s.updateDispatch(finalize, func(r repository) error {
		var err error
		code, err = r.finishMediaDeadline(finalize, item, evidence)
		return err
	}); err != nil {
		if len(monitors) > 0 && ctx.Err() == nil {
			monitors[0].RecordError(workermetrics.ErrorSubmissionTimeoutFinalize, time.Now())
		}
		logger.Warn("media deadline finalization deferred", "job_id", item.JobID)
	} else if code != "" {
		logger.Info("media deadline reached", "job_id", item.JobID, "code", code, "fresh_bill_verified", evidence != nil)
	}
}
