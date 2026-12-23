package generation

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"time"

	"ai-drama-studio-server/internal/aicost"
	"ai-drama-studio-server/internal/aicosttest"
	"ai-drama-studio-server/internal/jobs"
	"ai-drama-studio-server/internal/media"
	"ai-drama-studio-server/internal/models"
	"ai-drama-studio-server/internal/pricing"
)

type observedGeneration struct {
	Usage             pricing.Usage
	UsageUnavailable  bool `json:"usage_unavailable,omitempty"`
	OperatorConfirmed bool `json:"operator_confirmed,omitempty"`
	Reference         string
	Expires           *time.Time
	RequestedSeconds  uint64  `json:"requested_seconds,omitempty"`
	ActualSeconds     float64 `json:"actual_seconds,omitempty"`
	InputTokens       *int64  `json:"input_tokens,omitempty"`
	OutputTokens      *int64  `json:"output_tokens,omitempty"`
	ResultWidth       uint32  `json:"result_width,omitempty"`
	ResultHeight      uint32  `json:"result_height,omitempty"`
	InlineResponse    bool    `json:"inline_response,omitempty"`
}

func imageObservation(d dispatchRecord, contract dispatchContract, img aicost.ImageResult) (observedGeneration, error) {
	o := observedGeneration{Usage: pricing.Usage{Requests: 1}, Reference: img.ResultReference()}
	if o.Reference != "" {
		registry, err := media.NewRegistry([]media.Contract{{ModelID: d.Model, Endpoint: media.ImageGeneration,
			Reviewed: true, ContractPassed: true, Fields: map[string]media.Field{"prompt": {Values: []string{"unused"}}}, ResultHosts: contract.ResultHosts}})
		if err != nil || registry.ValidateResultURL(d.Model, media.ImageGeneration, o.Reference) != nil {
			o.Reference = ""
		}
	}
	if inline := img.ImageBytes(); len(inline) > 0 {
		mime, err := media.ValidateImage(inline)
		if err != nil {
			return o, err
		}
		o.ResultWidth, o.ResultHeight = media.ImageSize(inline, mime)
		if o.Reference == "" {
			o.Reference = "inline-image"
		}
	} else if o.Reference == "" {
		return o, ErrEvidence
	}
	return o, nil
}

func downloadImage(ctx context.Context, model, reference string, hosts []string) ([]byte, string, error) {
	registry, err := media.NewRegistry([]media.Contract{{ModelID: model, Endpoint: media.ImageGeneration,
		Reviewed: true, ContractPassed: true, Fields: map[string]media.Field{"prompt": {Values: []string{"unused"}}}, ResultHosts: hosts}})
	if err != nil {
		return nil, "", err
	}
	data, _, err := media.NewDownloader(registry).DownloadResult(ctx, model, media.ImageGeneration, func(context.Context) (string, error) { return reference, nil })
	if err != nil {
		return nil, "", err
	}
	mime, err := media.ValidateImage(data)
	return data, mime, err
}

func (s *Service) saveObservation(ctx context.Context, d dispatchRecord, o observedGeneration) error {
	return s.updateDispatch(ctx, func(r repository) error {
		raw, err := r.encodeObservation(ctx, &o)
		if err != nil {
			return err
		}
		return r.recordObservation(ctx, d, raw)
	})
}

func (r repository) encodeObservation(ctx context.Context, o *observedGeneration) ([]byte, error) {
	if o == nil {
		return nil, nil
	}
	if o.Reference != "" {
		if !validPostpayText(o.Reference, 8192) {
			return nil, ErrEvidence
		}
		expiry, err := r.dispatchExpiry(ctx)
		if err != nil {
			return nil, err
		}
		expiry = expiry.UTC().Truncate(time.Microsecond)
		o.Expires = &expiry
	}
	return json.Marshal(o)
}

func (s *Service) reconcile(ctx context.Context, userID string, d dispatchRecord, o observedGeneration, contract dispatchContract, p models.AICostUSDPricing, ledger UsageLedger, billingWorker bool) (dispatchRecord, error) {
	if contract.BillingMode == models.BillingResponseUsage {
		usage := o.Usage
		if o.OperatorConfirmed || !models.SupportsResponseBilling(d.Capability, contract.ResponseUnit) {
			return d, ErrEvidence
		}
		switch contract.ResponseUnit {
		case pricing.Request:
			if d.Capability != "text" && (o.Reference == "" || o.Expires == nil) &&
				!((d.Capability == "image_generation" || d.Capability == "image_edit") && o.InlineResponse) {
				return d, ErrEvidence
			}
			usage = pricing.Usage{Requests: 1}
		case pricing.Token:
			if o.UsageUnavailable || o.InputTokens == nil || o.OutputTokens == nil || *o.InputTokens < 0 || *o.OutputTokens < 0 {
				return s.settleResponseLedgerFallback(ctx, userID, d, o, contract, ledger, billingWorker)
			}
		}
		return s.settleObserved(ctx, userID, d, o, usage, PostpayEvidence{Source: "upstream_response", ResultReference: o.Reference, ResultExpiresAt: o.Expires})
	}
	if o.UsageUnavailable && !d.LedgerPriced {
		return d, ErrEvidence
	}
	evidence := PostpayEvidence{Source: "upstream_log", ResultReference: o.Reference, ResultExpiresAt: o.Expires, UpstreamEventID: d.RequestID,
		ConsumeRaw: d.Consume, RefundRaw: d.Refund}
	if d.NeedsWorkerBill {
		return d, nil // Only the ledger worker can retry with a fresh bill.
	}
	if d.Status != "settlement_pending" && d.Status != "succeeded" && !d.BillPosted {
		if ledger == nil || d.RequestID == "" {
			return d, ErrReconciliation
		}
		readLedger := ledger.ReconcileUsage
		if fastLedger, ok := ledger.(interface {
			ReconcileBillingUsage(context.Context, string, string) (aicosttest.UsageSummary, error)
		}); ok && billingWorker {
			readLedger = fastLedger.ReconcileBillingUsage
		}
		actual, err := readLedger(ctx, d.RequestID, d.Model)
		if err != nil {
			if errors.Is(err, aicosttest.ErrUsageConflict) {
				if saveErr := s.updateDispatch(ctx, func(r repository) error { return r.markMismatch(ctx, d.CallID) }); saveErr != nil {
					return d, saveErr
				}
			}
			return d, errors.Join(ErrReconciliation, err)
		}
		consume, refund, verified := verifiedLedgerBill(actual, contract.Billing.QuotaPerUSD)
		mismatch := !verified
		if verified && !d.LedgerPriced {
			expected, err := p.CalculateUSD(o.Usage)
			if err != nil {
				return d, ErrReconciliation
			}
			evidence.ConsumeRaw, evidence.RefundRaw = consume, refund
			mismatch = expected.Cmp(netUpstreamAmount(evidence)) != 0
		}
		if mismatch {
			if err := s.updateDispatch(ctx, func(r repository) error { return r.markMismatch(ctx, d.CallID) }); err != nil {
				return d, err
			}
			return d, ErrReconciliation
		}
		evidence.ConsumeRaw, evidence.RefundRaw = consume, refund
	}
	return s.settleObserved(ctx, userID, d, o, o.Usage, evidence)
}

// Fallback is only for an explicitly response-priced contract with a complete
// observed result but insufficient usage. It never changes the response price
// path or infers a charge without a matching original provider bill.
func (s *Service) settleResponseLedgerFallback(ctx context.Context, userID string, d dispatchRecord, o observedGeneration, contract dispatchContract, ledger UsageLedger, billingWorker bool) (dispatchRecord, error) {
	if ledger == nil || d.RequestID == "" || d.BillPosted || d.NeedsWorkerBill {
		return d, ErrEvidence
	}
	read := ledger.ReconcileUsage
	if fast, ok := ledger.(interface {
		ReconcileBillingUsage(context.Context, string, string) (aicosttest.UsageSummary, error)
	}); ok && billingWorker {
		read = fast.ReconcileBillingUsage
	}
	actual, err := read(ctx, d.RequestID, d.Model)
	if err != nil {
		return d, errors.Join(ErrReconciliation, err)
	}
	consume, refund, ok := verifiedLedgerBill(actual, contract.Billing.QuotaPerUSD)
	if !ok {
		return d, ErrReconciliation
	}
	return s.settleObserved(ctx, userID, d, o, pricing.Usage{}, PostpayEvidence{Source: "upstream_log", ResultReference: o.Reference,
		ResultExpiresAt: o.Expires, UpstreamEventID: d.RequestID, ConsumeRaw: consume, RefundRaw: refund})
}

func (s *Service) settleObserved(ctx context.Context, userID string, d dispatchRecord, o observedGeneration, usage pricing.Usage, evidence PostpayEvidence) (dispatchRecord, error) {
	var status Phase
	err := s.updateDispatch(ctx, func(r repository) error {
		result, err := (Store{}).SettlePostpayTx(ctx, r.tx, PostpaySettlementRequest{UserID: userID, JobID: d.JobID, CallID: d.CallID, Usage: usage, Evidence: &evidence})
		status = result.Status
		return err
	})
	if err == nil {
		d.Status = string(status)
		d.Downloadable = o.Expires != nil && o.Expires.After(time.Now())
	}
	return d, err
}

func (s *Service) Refresh(ctx context.Context, userID, keyID, jobID string) error {
	d, err := s.lookup(ctx, userID, keyID, jobID, false)
	if err != nil {
		return err
	}
	_, err = s.refreshDispatch(ctx, userID, keyID, d, "delivery")
	return err
}

func (s *Service) refreshDispatch(ctx context.Context, userID, keyID string, d dispatchRecord, lane string) (dispatchRecord, error) {
	if _, loaded := s.refreshes.LoadOrStore(d.JobID, struct{}{}); loaded {
		return d, nil
	}
	defer s.refreshes.Delete(d.JobID)
	// The authorization read may predate another completed refresh. Re-read
	// after acquiring the local claim before making any upstream request.
	var err error
	d, err = s.lookup(ctx, userID, keyID, d.JobID, false)
	if err != nil {
		return d, err
	}
	if d.Status == "succeeded" || d.Status == "failed" || d.Status == "expired" || d.Status == "submitting" {
		return d, nil
	}
	if d.NeedsWorkerBill {
		return d, nil
	}
	if lane == "delivery" && len(d.Observation) != 0 || lane == "billing" && len(d.Observation) == 0 {
		return d, nil
	}
	if d.Status == "submit_unknown" && d.TaskID == "" && len(d.Observation) == 0 {
		return d, nil
	}
	contract, p, err := readContract(d)
	if err != nil {
		return d, err
	}
	if d.LongVideoPoll && len(d.Observation) == 0 {
		var claimed bool
		err := s.updateDispatch(ctx, func(r repository) error {
			var err error
			claimed, err = r.claimLongVideoPoll(ctx, d)
			return err
		})
		if err != nil || !claimed {
			return d, err
		}
	}
	clients, ok := s.upstreamClients(d.Scope)
	if !ok {
		s.recordLongVideoPoll(ctx, d, false)
		return d, ErrServiceUnavailable
	}
	var o observedGeneration
	if len(d.Observation) == 0 {
		if clients.Media == nil || d.TaskID == "" {
			s.recordLongVideoPoll(ctx, d, false)
			return d, ErrReconciliation
		}
		var state, failureCode string
		switch d.Capability {
		case "image_generation", "image_edit":
			var image aicost.ImageResult
			image, err = clients.Media.GetImageStatus(ctx, d.TaskID)
			if err != nil || image.TaskID != d.TaskID {
				return d, ErrReconciliation
			}
			state, failureCode = image.Status, image.FailureCode
			s.recordProgress(ctx, d.JobID, state, image.Progress)
			if completedUpstream(state) {
				o = observedGeneration{Usage: pricing.Usage{Requests: 1}, Reference: "aicost-image:" + d.TaskID}
				if _, err = media.NewRegistry([]media.Contract{{ModelID: d.Model, Endpoint: media.ImageGeneration,
					Reviewed: true, ContractPassed: true, Fields: map[string]media.Field{"prompt": {Values: []string{"unused"}}}, ResultHosts: contract.ResultHosts}}); err != nil {
					return d, ErrReconciliation
				}
			}
		case "video_generation":
			poll, cancel := context.WithTimeout(ctx, 10*time.Second)
			video, err := clients.Media.GetVideoStatus(poll, d.TaskID)
			cancel()
			if err != nil || video.TaskID != d.TaskID {
				s.recordLongVideoPoll(ctx, d, false)
				return d, ErrReconciliation
			}
			state, failureCode = video.Status, video.FailureCode
			s.recordProgress(ctx, d.JobID, state, video.Progress)
			if completedUpstream(state) {
				o, err = videoCompletionObservation(d, contract, p.Unit())
				if err != nil {
					s.recordLongVideoPoll(ctx, d, false)
					return d, err
				}
			}
		default:
			return d, ErrReconciliation
		}
		if failedUpstream(state) {
			return s.recordUpstreamFailure(ctx, d, state, failureCode)
		}
		if !completedUpstream(state) {
			active := activeVideoUpstream(state)
			if d.LongVideoPoll && !active {
				s.recordLongVideoPoll(ctx, d, false)
			}
			if active && d.Status == string(SubmitUnknown) {
				var confirmed bool
				err := s.updateDispatch(ctx, func(r repository) error {
					var err error
					confirmed, err = r.confirmRunningMedia(ctx, d)
					return err
				})
				if err != nil {
					return d, err
				}
				if confirmed {
					d.Status, d.ErrorCode = string(Running), ""
				}
			}
			return d, nil
		}
		if err := s.saveObservation(ctx, d, o); err != nil {
			return d, err
		}
		if lane == "delivery" {
			return d, nil // Persisted evidence is the billing lane's durable queue.
		}
		d, err = s.lookup(ctx, userID, keyID, d.JobID, false)
		if err != nil {
			return d, err
		}
	}
	if json.Unmarshal(d.Observation, &o) != nil || (contract.BillingMode != models.BillingResponseUsage && !d.LedgerPriced && p.Unit() == pricing.Second && o.Usage.Seconds == 0) {
		return d, ErrReconciliation
	}
	if d.Capability != "text" {
		s.recordProgress(ctx, d.JobID, "reconciling", nil)
	}
	return s.reconcile(ctx, userID, d, o, contract, p, clients.Ledger, lane == "billing")
}

func (s *Service) recordUpstreamFailure(ctx context.Context, d dispatchRecord, status, code string) (dispatchRecord, error) {
	code = upstreamFailureCode(status, code)
	var failed bool
	err := s.updateDispatch(ctx, func(r repository) error {
		var err error
		failed, err = r.markDispatchFailed(ctx, d, code)
		return err
	})
	if err == nil && failed {
		d.Status, d.ErrorCode = "failed", code
	}
	return d, err
}

func upstreamFailureCode(status, code string) string {
	if safe := aicost.SafeMediaFailureCode(code); safe != "" {
		return safe
	}
	switch strings.ToLower(status) {
	case "content_filter":
		return "content_filter"
	case "rejected":
		return "upstream_rejected"
	case "cancelled", "canceled":
		return "upstream_cancelled"
	default:
		return "UPSTREAM_FAILED"
	}
}

func verifiedProviderFailureCode(code string) bool {
	return aicost.SafeMediaFailureCode(code) != "" || code == "UPSTREAM_FAILED" || code == "upstream_rejected" || code == "upstream_cancelled"
}

func completedUpstream(status string) bool {
	switch strings.ToLower(status) {
	case "completed", "succeeded", "success":
		return true
	}
	return false
}

func videoCompletionObservation(d dispatchRecord, contract dispatchContract, unit pricing.Unit) (observedGeneration, error) {
	o := observedGeneration{Reference: "aicost-video:" + d.TaskID}
	if contract.VideoUpscale != "" {
		// AICost bills the source length. Neither client settings nor the
		// output video duration are suitable estimates for settlement.
		return o, nil
	}
	seconds, ok := requestedVideoSeconds(d.RequestParameters)
	if !ok {
		if usesVideoLedgerWithoutDuration(d, contract, unit) {
			return o, nil // The verified provider ledger, not the output, determines the charge.
		}
		return observedGeneration{}, ErrReconciliation
	}
	o.RequestedSeconds = seconds
	if unit == pricing.Second {
		o.Usage.Seconds = seconds
	} else if unit == pricing.Request {
		o.Usage.Requests = 1
	}
	return o, nil
}

func usesVideoLedgerWithoutDuration(d dispatchRecord, contract dispatchContract, unit pricing.Unit) bool {
	return unit == pricing.Second && d.LedgerPriced && contract.VideoQuote.OptionalSeconds && videoDurationAbsent(d.RequestParameters)
}

func requestedVideoSeconds(parameters json.RawMessage) (uint64, bool) {
	var fields map[string]json.RawMessage
	if json.Unmarshal(parameters, &fields) != nil || fields == nil {
		return 0, false
	}
	for _, field := range []string{"count", "duration", "seconds"} {
		if raw := fields[field]; len(raw) != 0 {
			var seconds uint64
			if json.Unmarshal(raw, &seconds) != nil || seconds == 0 {
				return 0, false
			}
			return seconds, true
		}
	}
	return 0, false
}

func failedUpstream(status string) bool {
	switch strings.ToLower(status) {
	case "failed", "failure", "cancelled", "canceled", "error", "rejected", "content_filter":
		return true
	}
	return false
}

func (s *Service) Content(ctx context.Context, userID, keyID, jobID string) ([]byte, string, error) {
	d, err := s.lookup(ctx, userID, keyID, jobID, true)
	if err != nil {
		return nil, "", err
	}
	if !d.Downloadable {
		return nil, "", jobs.ErrNotFound
	}
	var o observedGeneration
	if json.Unmarshal(d.Observation, &o) != nil || o.OperatorConfirmed || o.Expires == nil || !o.Expires.After(time.Now()) {
		return nil, "", jobs.ErrNotFound
	}
	switch d.Capability {
	case "image_generation", "image_edit":
		contract, _, err := readContract(d)
		if err != nil {
			return nil, "", err
		}
		if d.TaskID == "" && strings.HasPrefix(o.Reference, "https://") {
			// A synchronous image may supply an allowed URL without a task ID.
			// Revalidate the original reference against the frozen host contract.
			return downloadImage(ctx, d.Model, o.Reference, contract.ResultHosts)
		}
		clients, ok := s.upstreamClients(d.Scope)
		if !ok || clients.Media == nil || d.TaskID == "" {
			return nil, "", ErrServiceUnavailable
		}
		image, err := clients.Media.GetImageResult(ctx, d.TaskID)
		if err != nil || !completedUpstream(image.Status) || image.TaskID != d.TaskID {
			return nil, "", jobs.ErrNotFound
		}
		if data := image.ImageBytes(); len(data) > 0 {
			mime, err := media.ValidateImage(data)
			return data, mime, err
		}
		reference := image.ResultReference()
		registry, err := media.NewRegistry([]media.Contract{{ModelID: d.Model, Endpoint: media.ImageGeneration,
			Reviewed: true, ContractPassed: true, Fields: map[string]media.Field{"prompt": {Values: []string{"unused"}}}, ResultHosts: contract.ResultHosts}})
		if err != nil || registry.ValidateResultURL(d.Model, media.ImageGeneration, reference) != nil {
			return nil, "", jobs.ErrNotFound
		}
		return downloadImage(ctx, d.Model, reference, contract.ResultHosts)
	case "video_generation":
		contract, p, err := readContract(d)
		if err != nil {
			return nil, "", err
		}
		clients, ok := s.upstreamClients(d.Scope)
		if !ok || clients.Media == nil || d.TaskID == "" {
			return nil, "", ErrServiceUnavailable
		}
		state, err := clients.Media.GetVideoStatus(ctx, d.TaskID)
		if err != nil || state.TaskID != d.TaskID || !completedUpstream(state.Status) {
			return nil, "", jobs.ErrNotFound
		}
		if contract.VideoUpscale == "" && contract.BillingMode != models.BillingResponseUsage && !usesVideoLedgerWithoutDuration(d, contract, p.Unit()) {
			seconds, ok := requestedVideoSeconds(d.RequestParameters)
			if !ok || !d.LedgerPriced && p.Unit() == pricing.Second && seconds != o.Usage.Seconds {
				return nil, "", jobs.ErrNotFound
			}
		}
		// The user explicitly requested the media bytes: stream the upstream
		// task content through memory and the response, but never persist it.
		data, err := clients.Media.GetVideoContent(ctx, d.TaskID)
		if err != nil {
			return nil, "", err
		}
		if err := media.ValidateVideo(data); err != nil {
			return nil, "", err
		}
		return data, "video/mp4", nil
	}
	return nil, "", jobs.ErrNotFound
}

func (s *Service) VideoContent(ctx context.Context, userID, keyID, jobID string) ([]byte, error) {
	data, mime, err := s.Content(ctx, userID, keyID, jobID)
	if err == nil && mime != "video/mp4" {
		return nil, jobs.ErrNotFound
	}
	return data, err
}
