package generation

import (
	"context"
	"encoding/json"
	"errors"
	"strconv"
	"strings"
	"time"

	"ai-drama-studio-server/internal/channelmap"
	"ai-drama-studio-server/internal/jobs"
	"ai-drama-studio-server/internal/media"
	"ai-drama-studio-server/internal/models"
	"ai-drama-studio-server/internal/pricing"
	"ai-drama-studio-server/internal/upstream"
	"ai-drama-studio-server/internal/upstreammedia"
	xiao "ai-drama-studio-server/internal/xiaoxiao/contract"
)

// ImageURL returns the verified reference for an owned image job without
// retrieving its bytes. Inline images use the platform's existing signed link.
func (s *Service) ImageURL(ctx context.Context, userID, keyID, jobID string) (string, error) {
	d, err := s.lookup(ctx, userID, keyID, jobID, true)
	if err != nil {
		return "", err
	}
	if !d.Downloadable || (d.Capability != "image_generation" && d.Capability != "image_edit") {
		return "", jobs.ErrNotFound
	}
	if aicostDirectMedia(d) {
		return readAICostDirectURL(d, time.Now())
	}
	var o observedGeneration
	if json.Unmarshal(d.Observation, &o) != nil || o.OperatorConfirmed || o.ImageCachePending {
		return "", jobs.ErrNotFound
	}
	if links := xiaoxiaoImageURLs(d, o, time.Now()); len(links) > 0 {
		return links[0], nil
	}
	if d.Scope == models.XiaoxiaoCatalogScope && len(o.DirectURLs) > 0 {
		return "", jobs.ErrNotFound
	}
	if len(o.HostedImages) > 0 && o.HostedExpires != nil && o.HostedExpires.After(time.Now()) {
		if _, err := s.ResultAssets.AssetForURL(ctx, userID, jobID, o.HostedImages[0]); err == nil {
			return o.HostedImages[0], nil
		}
		return "", jobs.ErrNotFound
	}
	if d.Scope == models.XiaoxiaoCatalogScope && o.URLDelivered && media.ValidAnonymousResultURL(o.Reference) {
		return o.Reference, nil
	}
	// Historical images are cached on first preview, using the same validated
	// download path and owner-scoped cache as new results.
	if o.Reference == "" {
		return "", jobs.ErrNotFound
	}
	links, _, err := s.cacheImageOutputs(ctx, userID, jobID, []string{o.Reference}, func(work context.Context, _ string) ([]byte, error) {
		data, _, err := s.Content(work, userID, keyID, jobID)
		return data, err
	})
	if err != nil {
		return "", err
	}
	return links[0], nil
}

type observedGeneration struct {
	Stream                  *bool `json:"stream,omitempty"`
	Usage                   pricing.Usage
	UsageUnavailable        bool    `json:"usage_unavailable,omitempty"`
	ResponseTokensMatched   bool    `json:"response_tokens_matched,omitempty"`
	TokenTierInput          *uint64 `json:"token_tier_input,omitempty"`
	OperatorConfirmed       bool    `json:"operator_confirmed,omitempty"`
	Reference               string
	Expires                 *time.Time
	RequestedSeconds        uint64     `json:"requested_seconds,omitempty"`
	ActualSeconds           float64    `json:"actual_seconds,omitempty"`
	ResultResolution        string     `json:"result_resolution,omitempty"`
	ResultSize              string     `json:"result_size,omitempty"`
	ResultQuality           string     `json:"result_quality,omitempty"`
	ResultAspectRatio       string     `json:"result_aspect_ratio,omitempty"`
	InputTokens             *int64     `json:"input_tokens,omitempty"`
	OutputTokens            *int64     `json:"output_tokens,omitempty"`
	ResultWidth             uint32     `json:"result_width,omitempty"`
	ResultHeight            uint32     `json:"result_height,omitempty"`
	InlineResponse          bool       `json:"inline_response,omitempty"`
	URLDelivered            bool       `json:"url_delivered,omitempty"`
	ImageCachePending       bool       `json:"image_cache_pending,omitempty"`
	ImageSources            []string   `json:"image_sources,omitempty"`
	HostedImages            []string   `json:"hosted_images,omitempty"`
	VideoCompletionVerified bool       `json:"video_completion_verified,omitempty"`
	VideoCachePending       bool       `json:"video_cache_pending,omitempty"`
	HostedURL               string     `json:"hosted_url,omitempty"`
	HostedExpires           *time.Time `json:"hosted_expires,omitempty"`
	DirectURLs              []string   `json:"direct_urls,omitempty"`
}

func imageObservation(d dispatchRecord, contract dispatchContract, img upstreammedia.ImageResult) (observedGeneration, error) {
	o := observedGeneration{Usage: pricing.Usage{Requests: 1}, Reference: img.ResultReference()}
	o.ResultSize = safePriceOption(img.PriceParameters.Size)
	o.ResultQuality = safePriceOption(img.PriceParameters.Quality)
	o.ResultAspectRatio = safePriceOption(img.PriceParameters.AspectRatio)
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
	} else {
		o.URLDelivered = true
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

func downloadBoundImage(ctx context.Context, model, reference string, hosts []string, provider any) ([]byte, string, error) {
	if reader, ok := provider.(interface {
		DownloadImageResultProbed(context.Context, string, string, []string) ([]byte, string, error)
	}); ok {
		return reader.DownloadImageResultProbed(ctx, model, reference, hosts)
	}
	if reader, ok := provider.(interface {
		DownloadImageResult(context.Context, string, string, []string) ([]byte, string, error)
	}); ok {
		return reader.DownloadImageResult(ctx, model, reference, hosts)
	}
	return downloadImage(ctx, model, reference, hosts)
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
		var expiry time.Time
		if len(o.DirectURLs) != 0 && o.Expires != nil {
			expiry = *o.Expires // Never extend the first persisted direct result window.
		} else {
			var err error
			expiry, err = r.dispatchExpiry(ctx)
			if err != nil {
				return nil, err
			}
			if o.HostedExpires != nil {
				expiry = *o.HostedExpires
			}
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
		if d.Scope == models.XiaoxiaoCatalogScope && (contract.ResponseUnit != contract.xiaoxiaoBillingUnit(d.Capability) ||
			(d.Capability == "image_generation" || d.Capability == "image_edit") &&
				(d.TaskID != "" || o.Reference == "" || o.Expires == nil ||
					((o.ResultWidth == 0 || o.ResultHeight == 0) &&
						!(contract.ResponseUnit == pricing.Request && o.URLDelivered && strings.HasPrefix(o.Reference, "https://"))))) {
			return d, ErrEvidence
		}
		if platformOwnedXiaoxiaoVideo(d, contract) && !verifiedPlatformXiaoxiaoVideoUsage(d, contract.ResponseUnit, o) {
			// Previously hosted platform orders predate the completion flag, but
			// carry a validated cache and a bound receipt from the prior path.
			if o.VideoCompletionVerified || o.HostedURL == "" || o.HostedExpires == nil ||
				d.TaskID == "" || o.Reference != "xiaoxiao-video:"+d.TaskID || o.UsageUnavailable ||
				contract.ResponseUnit == pricing.Request && o.Usage != (pricing.Usage{Requests: 1}) {
				return d, ErrEvidence
			}
		}
		if contract.XiaoxiaoVideo != nil && (d.TaskID == "" || o.Reference != "xiaoxiao-video:"+d.TaskID || o.Expires == nil ||
			o.UsageUnavailable || contract.ResponseUnit == pricing.Request && o.Usage != (pricing.Usage{Requests: 1})) {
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
			if !responseTokensBillable(o, d.Scope == models.XiaoxiaoCatalogScope) {
				return d, ErrEvidence
			}
		case pricing.Second:
			if o.Usage.Seconds == 0 || o.Reference == "" || o.Expires == nil ||
				d.Scope != models.XiaoxiaoCatalogScope && (o.RequestedSeconds == 0 || o.Usage.Seconds > o.RequestedSeconds) {
				return d, ErrEvidence
			}
		case pricing.Image:
			if o.UsageUnavailable || o.Usage.Images == 0 || o.Usage != (pricing.Usage{Images: o.Usage.Images}) ||
				o.Reference == "" && !o.InlineResponse {
				return d, ErrEvidence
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
			ReconcileBillingUsage(context.Context, string, string) (upstream.UsageSummary, error)
		}); ok && billingWorker {
			readLedger = fastLedger.ReconcileBillingUsage
		}
		actual, err := readLedger(ctx, d.RequestID, d.Model)
		if err != nil {
			if errors.Is(err, upstream.ErrUsageConflict) {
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

func matchesResponseTokenUsage(usage pricing.Usage, input, output uint64) bool {
	// Subtract within bounds so even malformed persisted counts cannot wrap
	// and accidentally reproduce the observed prompt total.
	return usage.Output == output && usage.UncachedInput <= input && usage.CacheRead <= input-usage.UncachedInput &&
		usage.CacheWrite == input-usage.UncachedInput-usage.CacheRead
}

func (s *Service) settleObserved(ctx context.Context, userID string, d dispatchRecord, o observedGeneration, usage pricing.Usage, evidence PostpayEvidence) (dispatchRecord, error) {
	var status Phase
	err := s.updateDispatch(ctx, func(r repository) error {
		result, err := (Store{}).SettlePostpayTx(ctx, r.tx, PostpaySettlementRequest{UserID: userID, JobID: d.JobID, CallID: d.CallID, Usage: usage, Evidence: &evidence, observation: &o})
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
	if _, loaded := s.refreshes.LoadOrStore(lane+":"+d.JobID, struct{}{}); loaded {
		return d, nil
	}
	defer s.refreshes.Delete(lane + ":" + d.JobID)
	// The authorization read may predate another completed refresh. Re-read
	// after acquiring the local claim before making any upstream request.
	var err error
	d, err = s.lookup(ctx, userID, keyID, d.JobID, false)
	if err != nil {
		return d, err
	}
	if lane == responseBillingLane {
		var observation observedGeneration
		unusable := len(d.Observation) == 0 ||
			(json.Unmarshal(d.Observation, &observation) == nil && observation.UsageUnavailable)
		if unusable {
			decided, err := s.decideUnbillableResponse(ctx, d)
			if err != nil || decided {
				return d, err
			}
		}
	}
	if lane == "delivery" && aicostDirectMedia(d) {
		return s.refreshAICostDirectDelivery(ctx, d)
	}
	if d.Scope == models.AICostCatalogScope {
		return d, nil // Exact-channel AICost settlement has its own independent worker; never fall back to legacy.
	}
	if lane == responseBillingLane && d.XiaoxiaoTerms != nil {
		var observation observedGeneration
		if json.Unmarshal(d.Observation, &observation) == nil && observation.UsageUnavailable {
			return d, nil // The independent statement lane can still settle the order.
		}
		return d, s.postXiaoxiaoResponse(ctx, userID, d)
	}
	if lane == statementBillLane && d.XiaoxiaoTerms != nil {
		// The statement lane never depends on a response or downloads media.
		// A confirmed but previously unposted statement can also resume here.
		if d.StatementConfirmed && d.BillPosted || d.RequestID == "" && d.TaskID == "" {
			return d, nil
		}
		clients, ok := s.upstreamClients(d.Scope)
		if !ok {
			return d, ErrServiceUnavailable
		}
		return d, s.reconcileXiaoxiaoStatement(ctx, userID, d, *d.XiaoxiaoTerms, clients)
	}
	var cacheObservation observedGeneration
	if json.Unmarshal(d.Observation, &cacheObservation) == nil && cacheObservation.VideoCachePending && lane == "delivery" &&
		d.Status != string(Failed) && d.Status != "expired" {
		return s.finishPendingVideoCache(ctx, userID, d, cacheObservation)
	}
	if cacheObservation.ImageCachePending {
		if lane == "delivery" {
			return s.finishImageCache(ctx, userID, d)
		}
		return d, nil
	}
	if d.Status == "succeeded" || d.Status == "failed" || d.Status == "expired" || d.Status == "submitting" {
		return d, nil
	}
	if d.NeedsWorkerBill {
		return d, nil
	}
	if lane == "delivery" && len(d.Observation) != 0 || lane != "delivery" && len(d.Observation) == 0 ||
		d.Status == "submit_unknown" && d.TaskID == "" && len(d.Observation) == 0 {
		return d, nil
	}
	contract, p, err := readContract(d)
	if err != nil {
		return d, err
	}
	if lane == responseBillingLane {
		if contract.BillingMode != models.BillingResponseUsage || cacheObservation.VideoCachePending {
			return d, nil
		}
		var o observedGeneration
		if json.Unmarshal(d.Observation, &o) != nil {
			return d, ErrEvidence
		}
		return s.reconcile(ctx, userID, d, o, contract, p, nil, false)
	}
	if lane == statementBillLane && contract.BillingMode == models.BillingResponseUsage {
		return d, nil
	}
	clients, ok := s.upstreamClients(d.Scope)
	if !ok {
		return d, ErrServiceUnavailable
	}
	var o observedGeneration
	if len(d.Observation) == 0 {
		if clients.Media == nil || d.TaskID == "" {
			return d, ErrReconciliation
		}
		var state, failureCode string
		switch d.Capability {
		case "image_generation", "image_edit":
			if d.Scope == models.XiaoxiaoCatalogScope {
				return d, ErrEvidence // No verified async image completion/refund envelope.
			}
			var image upstreammedia.ImageResult
			image, err = clients.Media.GetImageStatus(ctx, d.TaskID)
			if err != nil || image.TaskID != d.TaskID {
				return d, ErrReconciliation
			}
			state, failureCode = image.Status, image.FailureCode
			s.recordProgress(ctx, d.JobID, state, image.Progress, s.ResultAssets != nil)
			if completedUpstream(state) {
				result, resultErr := clients.Media.GetImageResult(ctx, d.TaskID)
				if resultErr != nil || result.TaskID != d.TaskID || !completedUpstream(result.Status) {
					return d, ErrReconciliation
				}
				result, err = s.storeGeneratedImages(ctx, userID, d.JobID, result)
				if err != nil {
					return d, err
				}
				o, err = imageObservation(d, contract, result)
				if err != nil {
					return d, err
				}
				if p.Unit() == pricing.Image {
					o.Usage = pricing.Usage{Images: uint64(1 + len(result.AdditionalImages()))}
				}
				sources := imageSources(result)
				if len(sources) == 0 {
					return d, ErrEvidence
				}
				links, expiry, cacheErr := s.cacheImageOutputs(ctx, userID, d.JobID, sources, func(work context.Context, source string) ([]byte, error) {
					data, _, err := downloadBoundImage(work, d.Model, source, contract.ResultHosts, clients.Media)
					return data, err
				})
				if cacheErr != nil {
					o.ImageCachePending = true
					o.ImageSources = sources
					o.Reference = ""
					o.URLDelivered = false
				} else {
					o.setHostedImages(links, expiry)
				}
			}
		case "video_generation":
			getStatus, getContent, err := dispatchVideoReaders(d, clients.Media, contract)
			if err != nil {
				return d, err
			}
			video, err := getStatus(ctx, d.TaskID)
			if err != nil || video.TaskID != d.TaskID {
				return d, ErrReconciliation
			}
			state, failureCode = video.Status, video.FailureCode
			s.recordProgress(ctx, d.JobID, state, video.Progress, s.ResultAssets != nil)
			if completedUpstream(state) {
				if d.Scope == models.XiaoxiaoCatalogScope && (contract.BillingMode == models.BillingResponseUsage || contract.XiaoxiaoStatement != nil) {
					o, err = xiaoxiaoVideoObservation(d, contract, video)
					if errors.Is(err, ErrEvidence) && contract.XiaoxiaoStatement != nil && !platformOwnedXiaoxiaoVideo(d, contract) && video.DurationSeconds == 0 && video.Width == 0 && video.Height == 0 {
						// An authenticated completion with the original task ID and a
						// usable output can be delivered without billing metadata.
						// The Worker must then use the statement, not estimated seconds.
						o, err = observedGeneration{Reference: "xiaoxiao-video:" + d.TaskID, UsageUnavailable: true}, nil
					}
				} else {
					o, err = videoCompletionObservation(d, contract, p.Unit())
				}
				if err != nil {
					return d, err
				}
				if o.VideoCompletionVerified && contract.XiaoxiaoStatement != nil {
					// Commit the receipt before any download. Billing can use it
					// even if hosting is slow, fails, or the process restarts.
					o.VideoCachePending = true
					if err := s.savePendingVideo(ctx, userID, d, o); err != nil {
						return d, err
					}
					if !o.UsageUnavailable {
						s.queueXiaoxiaoBilling(userID, d.JobID)
					}
					return s.finishPendingVideoCache(ctx, userID, d, o)
				}
				{
					if err := s.hostVideoResult(ctx, userID, d.JobID, &o, func(work context.Context) ([]byte, error) {
						return getContent(work, d.TaskID)
					}); err != nil {
						if errors.Is(err, upstreammedia.ErrVideoResultExpired) {
							// The original task was re-polled before the source returned
							// Gone. Keep billing reconciliation independent of delivery.
							var failed bool
							saveErr := s.updateDispatch(ctx, func(r repository) error {
								var err error
								failed, err = r.markDispatchFailed(ctx, d, "VIDEO_RESULT_EXPIRED")
								return err
							})
							if saveErr == nil && failed {
								d.Status = "failed"
							}
							return d, saveErr
						}
						return d, err // Leave the original task pending for the next scan.
					}
				}
			}
		default:
			return d, ErrReconciliation
		}
		if failedUpstream(state) {
			return s.recordTerminalUpstreamFailure(ctx, d, state, failureCode)
		}
		if !completedUpstream(state) {
			if d.Status == string(SubmitUnknown) {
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
					d.Status = string(Running)
				}
			}
			return d, nil
		}
		if err := s.saveObservation(ctx, d, o); err != nil {
			return d, err
		}
		if contract.XiaoxiaoStatement != nil {
			d.Status = string(Succeeded)
		}
		if !o.UsageUnavailable && (contract.XiaoxiaoStatement != nil || contract.BillingMode == models.BillingResponseUsage) {
			s.queueXiaoxiaoBilling(userID, d.JobID)
		}
		return d, nil // Persisted evidence is the billing lanes' durable queue.
	}
	if json.Unmarshal(d.Observation, &o) != nil || (contract.XiaoxiaoStatement == nil && contract.BillingMode != models.BillingResponseUsage && !d.LedgerPriced && p.Unit() == pricing.Second && o.Usage.Seconds == 0) {
		return d, ErrReconciliation
	}
	if d.Capability != "text" {
		s.recordProgress(ctx, d.JobID, "reconciling", nil, false)
	}
	return s.reconcile(ctx, userID, d, o, contract, p, clients.Ledger, lane == statementBillLane)
}

func (s *Service) recordUpstreamFailure(ctx context.Context, d dispatchRecord, status, code string) (dispatchRecord, error) {
	var failed bool
	err := s.updateDispatch(ctx, func(r repository) error {
		var err error
		failed, err = r.markDispatchFailed(ctx, d, upstreamFailureCode(status, code))
		return err
	})
	if err == nil && failed {
		d.Status = "failed"
	}
	return d, err
}

// A terminal provider status is authoritative for delivery. Release an unused
// hold only when the repository also verifies that no financial evidence exists.
func (s *Service) recordTerminalUpstreamFailure(ctx context.Context, d dispatchRecord, status, code string) (dispatchRecord, error) {
	var failed bool
	err := s.updateDispatch(ctx, func(r repository) error {
		var err error
		failed, err = r.markDispatchFailure(ctx, d, upstreamFailureCode(status, code), true)
		return err
	})
	if err == nil && failed {
		d.Status = "failed"
	}
	return d, err
}

const upstreamBadGatewayCode = "UPSTREAM_BAD_GATEWAY"

// A gateway error or timeout can occur after the provider accepted work.
// A code in a gateway error envelope does not prove the provider rejected it.
func definitiveUpstreamRejection(status int, body []byte) bool {
	switch status {
	case 400, 401, 403, 404, 405, 413, 415, 422, 429:
	default:
		return false
	}
	var envelope map[string]json.RawMessage
	if json.Unmarshal(body, &envelope) != nil || envelope == nil {
		return false
	}
	for _, key := range []string{"error", "message"} {
		raw := strings.TrimSpace(string(envelope[key]))
		if raw == "" || raw == "null" || raw == `""` || raw == "{}" || raw == "[]" {
			continue
		}
		var message string
		var object map[string]json.RawMessage
		if json.Unmarshal(envelope[key], &message) == nil && strings.TrimSpace(message) != "" ||
			json.Unmarshal(envelope[key], &object) == nil && len(object) > 0 {
			return true
		}
	}
	return false
}

func upstreamFailureCode(status, code string) string {
	if code == upstreamBadGatewayCode {
		return code
	}
	if safe := upstreammedia.SafeMediaFailureCode(code); safe != "" {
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

func completedUpstream(status string) bool {
	switch strings.ToLower(status) {
	case "completed", "succeeded", "success":
		return true
	}
	return false
}

func xiaoxiaoVideoObservation(d dispatchRecord, contract dispatchContract, video upstreammedia.VideoStatus) (observedGeneration, error) {
	if platformOwnedXiaoxiaoVideo(d, contract) {
		if d.TaskID == "" || video.TaskID != d.TaskID || !completedUpstream(video.Status) {
			return observedGeneration{}, ErrEvidence
		}
		seconds, _ := requestedVideoSeconds(d.RequestParameters)
		o := observedGeneration{Reference: "xiaoxiao-video:" + d.TaskID, RequestedSeconds: seconds,
			ActualSeconds: float64(video.DurationSeconds), ResultResolution: videoResultResolution(video),
			ResultWidth: positiveVideoDimension(video.Width), ResultHeight: positiveVideoDimension(video.Height),
			VideoCompletionVerified: true}
		switch contract.ResponseUnit {
		case pricing.Request:
			o.Usage.Requests = 1
		case pricing.Second:
			o.Usage.Seconds = video.DurationSeconds
			o.UsageUnavailable = video.DurationSeconds == 0
		default:
			return observedGeneration{}, ErrEvidence
		}
		return o, nil
	}
	if contract.XiaoxiaoConfiguredVideo {
		if d.TaskID == "" || video.TaskID != d.TaskID || !completedUpstream(video.Status) {
			return observedGeneration{}, ErrEvidence
		}
		seconds, _ := requestedVideoSeconds(d.RequestParameters)
		return observedGeneration{Reference: "xiaoxiao-video:" + d.TaskID, RequestedSeconds: seconds,
			ActualSeconds: float64(video.DurationSeconds), ResultResolution: videoResultResolution(video),
			ResultWidth: positiveVideoDimension(video.Width), ResultHeight: positiveVideoDimension(video.Height),
			Usage: pricing.Usage{Seconds: video.DurationSeconds}, UsageUnavailable: video.DurationSeconds == 0}, nil
	}
	spec := contract.XiaoxiaoVideo
	if spec == nil {
		legacy := xiao.LegacyVideoContract()
		spec = &legacy
	}
	var fields map[string]json.RawMessage
	if json.Unmarshal(d.RequestParameters, &fields) != nil || fields == nil {
		return observedGeneration{}, ErrEvidence
	}
	if count := fields["count"]; count != nil {
		if fields["seconds"] != nil || fields["duration"] != nil {
			return observedGeneration{}, ErrEvidence
		}
		fields["seconds"] = count
	}
	settings, ok := spec.Settings(fields)
	if !ok || d.Model != spec.Model || d.TaskID == "" || video.TaskID != d.TaskID || !completedUpstream(video.Status) ||
		contract.ResponseUnit != spec.BillingUnit {
		return observedGeneration{}, ErrEvidence
	}
	usage := pricing.Usage{Seconds: video.DurationSeconds}
	unavailable := video.DurationSeconds == 0
	if spec.BillingUnit == pricing.Request {
		usage = pricing.Usage{Requests: 1}
		unavailable = false
	}
	return observedGeneration{Reference: "xiaoxiao-video:" + d.TaskID, RequestedSeconds: settings.Seconds,
		ActualSeconds: float64(video.DurationSeconds), ResultResolution: videoResultResolution(video),
		ResultWidth: positiveVideoDimension(video.Width), ResultHeight: positiveVideoDimension(video.Height),
		Usage: usage, UsageUnavailable: unavailable}, nil
}

func platformOwnedXiaoxiaoVideo(d dispatchRecord, contract dispatchContract) bool {
	return contract.PlatformOwned && d.Scope == models.XiaoxiaoCatalogScope && d.Capability == "video_generation"
}

func verifiedPlatformXiaoxiaoVideoUsage(d dispatchRecord, unit pricing.Unit, o observedGeneration) bool {
	if !o.VideoCompletionVerified || o.UsageUnavailable || o.OperatorConfirmed || d.TaskID == "" || o.Reference != "xiaoxiao-video:"+d.TaskID {
		return false
	}
	switch unit {
	case pricing.Request:
		return o.Usage == (pricing.Usage{Requests: 1})
	case pricing.Second:
		return o.Usage.Seconds > 0 && o.Usage == (pricing.Usage{Seconds: o.Usage.Seconds})
	}
	return false
}

func dispatchVideoReaders(d dispatchRecord, upstream operatorProbeMedia, contract dispatchContract) (func(context.Context, string) (upstreammedia.VideoStatus, error), func(context.Context, string) ([]byte, error), error) {
	if platformOwnedXiaoxiaoVideo(d, contract) {
		// The platform wire uses the native task envelope; historical model
		// rules must not select a parser for this job.
		contract.XiaoxiaoConfiguredVideo = true
	}
	return videoReaders(upstream, contract)
}

func positiveVideoDimension(n int) uint32 {
	if n <= 0 || n > 65535 {
		return 0
	}
	return uint32(n)
}

// Prefer the provider's reported tier. Pixel metadata can identify a tier
// when the provider omits its label. Never substitute the requested tier.
func videoResultResolution(video upstreammedia.VideoStatus) string {
	resolution := strings.ToLower(strings.TrimSpace(video.Resolution))
	if strings.HasSuffix(resolution, "p") {
		n, err := strconv.Atoi(strings.TrimSuffix(resolution, "p"))
		if err == nil && n > 0 && n <= 8192 {
			return strconv.Itoa(n) + "p"
		}
	}
	if video.Width > 0 && video.Height > 0 && video.Width <= 8192 && video.Height <= 8192 {
		return strconv.Itoa(min(video.Width, video.Height)) + "p"
	}
	return ""
}

func videoReaders(upstream operatorProbeMedia, contract dispatchContract) (func(context.Context, string) (upstreammedia.VideoStatus, error), func(context.Context, string) ([]byte, error), error) {
	status, content, err := videoReadersUnmapped(upstream, contract)
	if err != nil || contract.ChannelMapping == nil {
		return status, content, err
	}
	mapping := *contract.ChannelMapping
	return func(ctx context.Context, id string) (upstreammedia.VideoStatus, error) {
			return status(channelmap.With(ctx, mapping), id)
		}, func(ctx context.Context, id string) ([]byte, error) {
			return content(channelmap.With(ctx, mapping), id)
		}, nil
}

func videoReadersUnmapped(upstream operatorProbeMedia, contract dispatchContract) (func(context.Context, string) (upstreammedia.VideoStatus, error), func(context.Context, string) ([]byte, error), error) {
	if contract.XiaoxiaoConfiguredVideo {
		client, ok := upstream.(xiaoxiaoConfiguredVideoUpstream)
		if !ok {
			return nil, nil, ErrServiceUnavailable
		}
		return func(ctx context.Context, id string) (upstreammedia.VideoStatus, error) {
				return client.GetConfiguredVideoStatus(ctx, contract.ResultHosts, id)
			}, func(ctx context.Context, id string) ([]byte, error) {
				if probe, ok := upstream.(interface {
					GetConfiguredVideoContentProbed(context.Context, []string, string) ([]byte, error)
				}); ok {
					return probe.GetConfiguredVideoContentProbed(ctx, contract.ResultHosts, id)
				}
				return client.GetConfiguredVideoContent(ctx, contract.ResultHosts, id)
			}, nil
	}
	if contract.XiaoxiaoVideo != nil {
		client, ok := upstream.(xiaoxiaoContractVideoUpstream)
		if !ok {
			return nil, nil, ErrServiceUnavailable
		}
		return func(ctx context.Context, id string) (upstreammedia.VideoStatus, error) {
				return client.GetVideoStatusWithContract(ctx, *contract.XiaoxiaoVideo, contract.ResultHosts, id)
			}, func(ctx context.Context, id string) ([]byte, error) {
				if probe, ok := upstream.(interface {
					GetVideoContentWithContractProbed(context.Context, xiao.VideoContract, []string, string) ([]byte, error)
				}); ok {
					return probe.GetVideoContentWithContractProbed(ctx, *contract.XiaoxiaoVideo, contract.ResultHosts, id)
				}
				return client.GetVideoContentWithContract(ctx, *contract.XiaoxiaoVideo, contract.ResultHosts, id)
			}, nil
	}
	if probe, ok := upstream.(interface {
		GetVideoContentProbed(context.Context, string) ([]byte, error)
	}); ok {
		return upstream.GetVideoStatus, probe.GetVideoContentProbed, nil
	}
	return upstream.GetVideoStatus, upstream.GetVideoContent, nil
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
	if !d.Downloadable || aicostDirectMedia(d) {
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
		if data, mime, err := s.ResultAssets.ReadResult(o.Reference); err == nil {
			return data, mime, nil
		}
		if (d.TaskID == "" || d.Scope == models.XiaoxiaoCatalogScope) &&
			(strings.HasPrefix(o.Reference, "https://") || strings.HasPrefix(o.Reference, "http://")) {
			// The recorded observation already contains the verified result URL,
			// even when the job also has an upstream task ID. Re-fetching the
			// entire task result can block on a large response before downloading
			// the same image. Validate the recorded URL before fetching it.
			if !validObservedImageURL(d.Model, o.Reference, contract.ResultHosts) {
				return nil, "", jobs.ErrNotFound
			}
			var provider any
			if d.Scope == models.XiaoxiaoCatalogScope {
				clients, _ := s.upstreamClients(d.Scope)
				provider = clients.Media
			}
			return downloadBoundImage(ctx, d.Model, o.Reference, contract.ResultHosts, provider)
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
		if o.VideoCachePending {
			return nil, "", jobs.ErrNotFound
		}
		if o.HostedURL != "" {
			data, mime, err := s.ResultAssets.ReadResult(o.HostedURL)
			if err != nil || mime != "video/mp4" || media.ValidateVideo(data) != nil {
				return nil, "", jobs.ErrNotFound
			}
			return data, mime, nil
		}
		contract, p, err := readContract(d)
		if err != nil {
			return nil, "", err
		}
		clients, ok := s.upstreamClients(d.Scope)
		if !ok || clients.Media == nil || d.TaskID == "" {
			return nil, "", ErrServiceUnavailable
		}
		getStatus, getContent, err := dispatchVideoReaders(d, clients.Media, contract)
		if err != nil {
			return nil, "", err
		}
		state, err := getStatus(ctx, d.TaskID)
		if err != nil || state.TaskID != d.TaskID || !completedUpstream(state.Status) {
			return nil, "", jobs.ErrNotFound
		}
		if contract.VideoUpscale == "" && contract.XiaoxiaoStatement == nil && contract.BillingMode != models.BillingResponseUsage && !usesVideoLedgerWithoutDuration(d, contract, p.Unit()) {
			seconds, ok := requestedVideoSeconds(d.RequestParameters)
			if !ok || !d.LedgerPriced && p.Unit() == pricing.Second && seconds != o.Usage.Seconds {
				return nil, "", jobs.ErrNotFound
			}
		}
		// The user explicitly requested the media bytes: stream the upstream
		// task content through memory and the response, but never persist it.
		if contract.XiaoxiaoVideo != nil {
			if _, err := xiaoxiaoVideoObservation(d, contract, state); err != nil &&
				!(contract.XiaoxiaoStatement != nil && state.DurationSeconds == 0 && state.Width == 0 && state.Height == 0) {
				return nil, "", jobs.ErrNotFound
			}
		}
		data, err := getContent(ctx, d.TaskID)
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

func validObservedImageURL(model, reference string, hosts []string) bool {
	registry, err := media.NewRegistry([]media.Contract{{ModelID: model, Endpoint: media.ImageGeneration,
		Reviewed: true, ContractPassed: true, Fields: map[string]media.Field{"prompt": {Values: []string{"unused"}}}, ResultHosts: hosts}})
	return err == nil && registry.ValidateResultURL(model, media.ImageGeneration, reference) == nil
}

func (s *Service) VideoContent(ctx context.Context, userID, keyID, jobID string) ([]byte, error) {
	data, mime, err := s.Content(ctx, userID, keyID, jobID)
	if err == nil && mime != "video/mp4" {
		return nil, jobs.ErrNotFound
	}
	return data, err
}

// Decide only while holding the same owner/job/call locks as wallet settlement.
// The scan is a hint; concurrent posting or confirmation wins over this decision.
func (s *Service) decideUnbillableResponse(ctx context.Context, d dispatchRecord) (bool, error) {
	var decided bool
	err := s.updateDispatch(ctx, func(r repository) error {
		var err error
		decided, err = r.decideUnbillableResponse(ctx, d)
		return err
	})
	return decided, err
}
