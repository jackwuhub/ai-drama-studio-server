package generation

import (
	"context"
	"errors"
	"io"
	"log/slog"
	"strings"
	"time"

	"ai-drama-studio-server/internal/media"
	"ai-drama-studio-server/internal/tempassets"
	"ai-drama-studio-server/internal/upstreammedia"
)

func (s *Service) savePendingVideo(ctx context.Context, owner string, d dispatchRecord, o observedGeneration) error {
	return s.updateDispatch(ctx, func(r repository) error {
		return r.savePendingVideo(ctx, owner, d, o)
	})
}

func (s *Service) finishPendingVideoCache(ctx context.Context, owner string, d dispatchRecord, o observedGeneration) (dispatchRecord, error) {
	if d.Capability != "video_generation" || d.TaskID == "" || o.Reference != "xiaoxiao-video:"+d.TaskID || !o.VideoCompletionVerified || o.OperatorConfirmed {
		return d, ErrEvidence
	}
	contract, _, err := readContract(d)
	if err != nil {
		return d, err
	}
	clients, ok := s.upstreamClients(d.Scope)
	if !ok || clients.Media == nil {
		return d, ErrServiceUnavailable
	}
	_, getContent, err := dispatchVideoReaders(d, clients.Media, contract)
	if err != nil {
		return d, err
	}
	err = s.hostVideoResult(ctx, owner, d.JobID, &o, func(work context.Context) ([]byte, error) {
		return getContent(work, d.TaskID)
	})
	expired := errors.Is(err, upstreammedia.ErrVideoResultExpired)
	if err != nil && !expired {
		return d, err // Leave the pending receipt queued for another delivery attempt.
	}
	err = s.updateDispatch(ctx, func(r repository) error {
		return r.finishPendingVideo(ctx, owner, d, o, expired)
	})
	if err == nil {
		if expired {
			d.Status = string(Failed)
		} else {
			d.Status = string(Succeeded)
			d.Downloadable = true
		}
	}
	return d, err
}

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
	s.cacheProgress(ctx, job, nil)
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
		timeout := 3 * time.Minute
		if strings.HasPrefix(observation.Reference, "xiaoxiao-video:") {
			timeout = 8 * time.Minute
		}
		work, cancel := context.WithTimeout(ctx, timeout)
		work = media.WithVideoProbeObserver(work, func(e media.VideoProbeEvent) {
			if e.Stage == "sample" || e.Stage == "selected" || e.Stage == "slow_switch" || e.Stage == "interrupted" || e.Stage == "resumed" || e.Stage == "range_ignored" {
				slog.Info("video download transfer", "job_id", job, "stage", e.Stage, "route", e.Route+1, "bytes", e.Bytes, "elapsed_ms", e.Elapsed.Milliseconds(), "bytes_per_second", float64(e.Bytes)/max(e.Elapsed.Seconds(), 0.000001))
			}
		})
		if attempt > 0 {
			s.cacheProgress(work, job, nil)
		}
		reporter := cacheProgressReporter{parts: make([]cacheTransfer, 1), publish: func(p *float64) { s.cacheProgress(work, job, p) }}
		transfer := media.WithDownloadProgress(work, func(downloaded, total int64) { reporter.update(0, downloaded, total) })
		var asset tempassets.Asset
		asset, err = s.ResultAssets.PutVideoStream(work, owner, job, func(dst io.Writer) error {
			data, fetchErr := fetch(media.WithVideoDestination(transfer, dst))
			if fetchErr != nil {
				return fetchErr
			}
			// Older providers and test adapters still return a complete buffer.
			if len(data) > 0 {
				if media.ValidateVideo(data) != nil {
					return ErrEvidence
				}
				_, fetchErr = dst.Write(data)
			}
			return fetchErr
		})
		cancel()
		if err != nil {
			s.cacheProgress(ctx, job, nil)
		}
		if errors.Is(err, upstreammedia.ErrVideoResultExpired) {
			return err
		}
		if err == nil {
			observation.HostedURL = asset.URL
			expiry := asset.ExpiresAt
			observation.HostedExpires = &expiry
			return nil
		}
		if ctx.Err() != nil {
			return ctx.Err()
		}
	}
	return err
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
