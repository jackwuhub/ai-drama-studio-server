package generation

import (
	"context"
	"encoding/json"
	"time"

	"ai-drama-studio-server/internal/jobs"
	"ai-drama-studio-server/internal/media"
	"ai-drama-studio-server/internal/tempassets"
)

// MediaURL returns an owned result URL. Older videos are hosted on first access.
func (s *Service) MediaURL(ctx context.Context, owner, key, job string) (string, error) {
	d, err := s.lookup(ctx, owner, key, job, true)
	if err != nil {
		return "", err
	}
	if !d.Downloadable {
		return "", jobs.ErrNotFound
	}
	if aicostDirectMedia(d) {
		return readAICostDirectURL(d, time.Now())
	}
	if d.Capability == "image_generation" || d.Capability == "image_edit" {
		return s.ImageURL(ctx, owner, key, job)
	}
	if d.Capability != "video_generation" {
		return "", jobs.ErrNotFound
	}
	var observation observedGeneration
	if json.Unmarshal(d.Observation, &observation) != nil || observation.VideoCachePending || observation.Expires == nil || !observation.Expires.After(time.Now()) {
		return "", jobs.ErrNotFound
	}
	if observation.HostedURL != "" && observation.HostedExpires != nil && observation.HostedExpires.After(time.Now()) {
		return observation.HostedURL, nil
	}
	if asset, err := s.ResultAssets.ResultForJob(ctx, owner, job, "video/mp4"); err == nil {
		return asset.URL, nil
	}
	// Historical results have only an upstream task reference. Serialize their
	// first hosting so concurrent previews do not download the same file twice.
	claim := make(chan struct{})
	if existing, loaded := s.refreshes.LoadOrStore("host:"+job, claim); loaded {
		select {
		case <-ctx.Done():
			return "", ctx.Err()
		case <-existing.(chan struct{}):

		}
		if asset, err := s.ResultAssets.ResultForJob(ctx, owner, job, "video/mp4"); err == nil {
			return asset.URL, nil
		}
		return "", ErrReconciliation
	}
	defer func() { s.refreshes.Delete("host:" + job); close(claim) }()
	if asset, err := s.ResultAssets.ResultForJob(ctx, owner, job, "video/mp4"); err == nil {
		return asset.URL, nil
	}
	if s.ResultAssets == nil {
		return "", tempassets.ErrUnavailable
	}
	data, mime, err := s.Content(ctx, owner, key, job)
	if err != nil {
		return "", err
	}
	if mime != "video/mp4" || media.ValidateVideo(data) != nil {
		return "", ErrEvidence
	}
	assets, err := s.ResultAssets.PutBatch(ctx, owner, job, []tempassets.Upload{{Field: "video", MIME: mime, Data: data}})
	if err != nil {
		return "", err
	}
	return assets[0].URL, nil
}
