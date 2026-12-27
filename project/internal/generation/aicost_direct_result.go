package generation

import (
	"context"
	"encoding/json"
	"time"

	"ai-drama-studio-server/internal/channelmap"
	"ai-drama-studio-server/internal/jobs"
	"ai-drama-studio-server/internal/media"
	"ai-drama-studio-server/internal/models"
	"ai-drama-studio-server/internal/pricing"
	"ai-drama-studio-server/internal/upstreammedia"
)

func aicostDirectMedia(d dispatchRecord) bool {
	return d.Scope == models.AICostCatalogScope && !aicostHostedGemini(d) && (d.Capability == "image_generation" || d.Capability == "image_edit" || d.Capability == "video_generation")
}

// Gemini image responses carry inline bytes and use the platform image store.
func aicostHostedGemini(d dispatchRecord) bool {
	if d.Scope != models.AICostCatalogScope || (d.Capability != "image_generation" && d.Capability != "image_edit") {
		return false
	}
	var contract struct {
		ImageWireProtocol string `json:"image_wire_protocol"`
	}
	return json.Unmarshal(d.Constraints, &contract) == nil && contract.ImageWireProtocol == "gemini_generate_content"
}

func validAICostHostedGeminiReceipt(d dispatchRecord, o observedGeneration) bool {
	return aicostHostedGemini(d) && !o.OperatorConfirmed && !o.ImageCachePending &&
		o.HostedURL != "" && o.Reference == o.HostedURL && len(o.HostedImages) == 1 &&
		o.HostedImages[0] == o.HostedURL && o.HostedExpires != nil && o.Expires != nil
}

func aicostDirectReference(d dispatchRecord) string {
	if d.Capability == "video_generation" {
		if d.TaskID == "" {
			return ""
		}
		return "aicost-direct-video:" + d.TaskID
	}
	if d.TaskID != "" {
		return "aicost-direct-image:" + d.TaskID
	}
	return "aicost-direct-image"
}

func validAICostDirectReceipt(d dispatchRecord, o observedGeneration) bool {
	if !aicostDirectMedia(d) || o.Reference == "" || o.Reference != aicostDirectReference(d) ||
		o.OperatorConfirmed || o.ImageCachePending || o.VideoCachePending || len(o.DirectURLs) == 0 ||
		len(o.DirectURLs) > 16 || d.Capability == "video_generation" && len(o.DirectURLs) != 1 {
		return false
	}
	seen := make(map[string]bool, len(o.DirectURLs))
	for _, link := range o.DirectURLs {
		if seen[link] || !media.ValidAnonymousResultURL(link) {
			return false
		}
		seen[link] = true
	}
	return true
}

func aicostDirectURLs(d dispatchRecord, o observedGeneration, now time.Time) []string {
	if !d.Downloadable || o.Expires == nil || !o.Expires.After(now) || !validAICostDirectReceipt(d, o) {
		return nil
	}
	return o.DirectURLs
}

func readAICostDirectURL(d dispatchRecord, now time.Time) (string, error) {
	var o observedGeneration
	if json.Unmarshal(d.Observation, &o) == nil {
		if links := aicostDirectURLs(d, o, now); len(links) != 0 {
			return links[0], nil
		}
	}
	return "", jobs.ErrNotFound
}

func aicostImageObservation(d dispatchRecord, unit pricing.Unit, img upstreammedia.ImageResult) (observedGeneration, error) {
	if d.Capability == "video_generation" || d.TaskID != "" && (img.TaskID != d.TaskID || !completedUpstream(img.Status)) {
		return observedGeneration{}, ErrEvidence
	}
	links := []string{img.ResultReference()}
	for _, output := range img.AdditionalImages() {
		links = append(links, output.Reference)
	}
	o := observedGeneration{Reference: aicostDirectReference(d), DirectURLs: links, URLDelivered: true,
		ResultSize: safePriceOption(img.PriceParameters.Size), ResultQuality: safePriceOption(img.PriceParameters.Quality),
		ResultAspectRatio: safePriceOption(img.PriceParameters.AspectRatio)}
	if !validAICostDirectReceipt(d, o) {
		return observedGeneration{}, ErrEvidence
	}
	switch unit {
	case pricing.Image:
		o.Usage.Images = uint64(len(links))
	case pricing.Request:
		o.Usage.Requests = 1
	default:
		o.UsageUnavailable = true
	}
	return o, nil
}

func aicostVideoObservation(d dispatchRecord, unit pricing.Unit, video upstreammedia.VideoStatus) (observedGeneration, error) {
	if d.Capability != "video_generation" || video.TaskID != d.TaskID || !completedUpstream(video.Status) {
		return observedGeneration{}, ErrEvidence
	}
	seconds, _ := requestedVideoSeconds(d.RequestParameters)
	o := observedGeneration{Reference: aicostDirectReference(d), DirectURLs: []string{video.ResultURL}, URLDelivered: true,
		RequestedSeconds: seconds, ActualSeconds: float64(video.DurationSeconds), ResultResolution: videoResultResolution(video),
		ResultWidth: positiveVideoDimension(video.Width), ResultHeight: positiveVideoDimension(video.Height)}
	if !validAICostDirectReceipt(d, o) {
		return observedGeneration{}, ErrEvidence
	}
	switch unit {
	case pricing.Second:
		o.Usage.Seconds = video.DurationSeconds
		o.UsageUnavailable = video.DurationSeconds == 0
	case pricing.Request:
		o.Usage.Requests = 1
	default:
		o.UsageUnavailable = true
	}
	return o, nil
}

// refreshAICostDirectDelivery polls only an authenticated task metadata route.
// It must never call GetVideoContent, an anonymous asset CDN, or a cache.
func (s *Service) refreshAICostDirectDelivery(ctx context.Context, d dispatchRecord) (dispatchRecord, error) {
	if len(d.Observation) != 0 || d.TaskID == "" || d.Status == string(Failed) || d.Status == "expired" || d.Status == "submitting" {
		return d, nil
	}
	// Delivery consumes only frozen wire terms, not a tariff or statement.
	var contract dispatchContract
	if json.Unmarshal(d.Constraints, &contract) != nil || !contract.PlatformOwned ||
		contract.ChannelMapping != nil && contract.ChannelMapping.Validate() != nil {
		return d, ErrAdmission
	}
	unit := contract.ResponseUnit
	clients, ok := s.upstreamClients(d.Scope)
	if !ok || clients.Media == nil || d.AICostTerms == nil || clients.AICostCredentialRef == "" || clients.AICostCredentialRef != d.AICostTerms.CredentialRef {
		return d, ErrServiceUnavailable
	}
	work := upstreammedia.WithAnonymousResultURL(ctx)
	if contract.ChannelMapping != nil {
		work = channelmap.With(work, *contract.ChannelMapping)
	}
	var state, failureCode string
	var o observedGeneration
	if d.Capability == "video_generation" {
		video, err := clients.Media.GetVideoStatus(work, d.TaskID)
		if err != nil || video.TaskID != d.TaskID {
			return d, ErrReconciliation
		}
		state, failureCode = video.Status, video.FailureCode
		s.recordProgress(ctx, d.JobID, state, video.Progress, false)
		if completedUpstream(state) {
			o, err = aicostVideoObservation(d, unit, video)
			if err != nil {
				return d, err
			}
		}
	} else {
		image, err := clients.Media.GetImageResult(work, d.TaskID)
		if err != nil || image.TaskID != d.TaskID {
			return d, ErrReconciliation
		}
		state, failureCode = image.Status, image.FailureCode
		s.recordProgress(ctx, d.JobID, state, image.Progress, false)
		if completedUpstream(state) {
			o, err = aicostImageObservation(d, unit, image)
			if err != nil {
				return d, err
			}
		}
	}
	if failedUpstream(state) {
		return s.recordTerminalUpstreamFailure(ctx, d, state, failureCode)
	}
	if completedUpstream(state) {
		return d, s.saveObservation(ctx, d, o)
	}
	if d.Status == string(SubmitUnknown) {
		var confirmed bool
		err := s.updateDispatch(ctx, func(r repository) error {
			var err error
			confirmed, err = r.confirmRunningMedia(ctx, d)
			return err
		})
		if err == nil && confirmed {
			d.Status = string(Running)
		}
		return d, err
	}
	return d, nil
}
