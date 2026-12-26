package generation

import (
	"context"
	"errors"
	"time"

	"ai-drama-studio-server/internal/media"
	"ai-drama-studio-server/internal/tempassets"
	"ai-drama-studio-server/internal/upstreammedia"
)

// hostVideoResult publishes only a validated, durably stored copy. Failed
// attempts leave the original task available to the next delivery scan.
func (s *Service) hostVideoResult(ctx context.Context, owner, job string, observation *observedGeneration, fetch func(context.Context) ([]byte, error)) error {
	if s.ResultAssets == nil || observation == nil || fetch == nil {
		return tempassets.ErrUnavailable
	}
	// Share the same claim as on-demand historical hosting. A previous
	// attempt may have stored the file before the database update failed.
	claim := make(chan struct{})
	if existing, loaded := s.refreshes.LoadOrStore("host:"+job, claim); loaded {
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-existing.(chan struct{}):
		}
		return s.attachHostedVideo(ctx, owner, job, observation)
	}
	defer func() { s.refreshes.Delete("host:" + job); close(claim) }()
	if err := s.attachHostedVideo(ctx, owner, job, observation); err == nil {
		return nil
	} else if !errors.Is(err, tempassets.ErrNotFound) {
		return err
	}
	var data []byte
	var err error
	for attempt := 0; attempt < 3; attempt++ {
		if attempt > 0 {
			timer := time.NewTimer(time.Duration(attempt) * 500 * time.Millisecond)
			select {
			case <-ctx.Done():
				timer.Stop()
				return ctx.Err()
			case <-timer.C:
			}
		}
		work, cancel := context.WithTimeout(ctx, 3*time.Minute)
		data, err = fetch(work)
		cancel()
		if errors.Is(err, upstreammedia.ErrVideoResultExpired) {
			return err
		}
		if err == nil && media.ValidateVideo(data) == nil {
			break
		}
		if err == nil {
			err = ErrEvidence
		}
		data = nil
		if ctx.Err() != nil {
			return ctx.Err()
		}
	}
	if err != nil || len(data) == 0 {
		return err
	}
	assets, err := s.ResultAssets.PutResultUntil(ctx, owner, job, tempassets.Upload{Field: "video", MIME: "video/mp4", Data: data}, time.Now().Add(time.Hour))
	if err != nil {
		return err
	}
	observation.HostedURL = assets[0].URL
	expiry := assets[0].ExpiresAt
	observation.HostedExpires = &expiry
	return nil
}

func (s *Service) attachHostedVideo(ctx context.Context, owner, job string, observation *observedGeneration) error {
	asset, err := s.ResultAssets.ResultForJob(ctx, owner, job, "video/mp4")
	if err != nil {
		return err
	}
	observation.HostedURL = asset.URL
	expiry := asset.ExpiresAt
	observation.HostedExpires = &expiry
	return nil
}
