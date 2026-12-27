package generation

import (
	"context"
	"errors"
	"io"
	"log/slog"
	"time"

	"ai-drama-studio-server/internal/media"
	"ai-drama-studio-server/internal/tempassets"
	"ai-drama-studio-server/internal/upstreammedia"
)

const videoCacheAttemptLimit = 8 * time.Minute

// Give larger files a wider window without removing the absolute deadline.
// This is a delivery budget, not a minimum transfer speed.
func videoTransferBudget(size int64) time.Duration {
	if size <= 0 {
		return 6 * time.Minute
	}
	seconds := min(size/(512<<10), int64((7*time.Minute-90*time.Second)/time.Second))
	return 90*time.Second + time.Duration(seconds)*time.Second
}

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
		work, cancel := context.WithTimeout(ctx, videoCacheAttemptLimit)
		started := time.Now()
		attemptNumber := attempt + 1
		slog.InfoContext(work, "video cache attempt started", "job_id", job, "attempt", attemptNumber)
		reporter := cacheProgressReporter{parts: make([]cacheTransfer, 1), publish: func(p *float64) { s.cacheProgress(work, job, p) }}
		transfer := media.WithDownloadProgress(work, func(downloaded, total int64) { reporter.update(0, downloaded, total) })
		transfer = media.WithVideoTransferBudget(transfer, videoTransferBudget)
		transfer = media.WithVideoProbeObserver(transfer, func(event media.VideoProbeEvent) {
			slog.InfoContext(work, "video cache transport", "job_id", job, "attempt", attemptNumber,
				"route", event.Route+1, "stage", event.Stage, "bytes", event.Bytes,
				"total_bytes", event.Total, "protocol", event.Protocol, "elapsed_ms", event.Elapsed.Milliseconds())
		})
		var asset tempassets.Asset
		var transferErr error
		var downloadedAt time.Time
		asset, err = s.ResultAssets.PutVideoStream(work, owner, job, func(dst io.Writer) error {
			data, fetchErr := fetch(media.WithVideoDestination(transfer, dst))
			if fetchErr != nil {
				transferErr = fetchErr
				return fetchErr
			}
			downloadedAt = time.Now()
			// Older providers and test adapters still return a complete buffer.
			if len(data) > 0 {
				if media.ValidateVideo(data) != nil {
					return ErrEvidence
				}
				_, fetchErr = dst.Write(data)
			}
			return fetchErr
		})
		attemptErr := work.Err()
		cancel()
		if err != nil {
			s.retryCacheProgress(ctx, job)
			reason := "storage_or_validation"
			switch {
			case errors.Is(err, upstreammedia.ErrVideoResultExpired):
				reason = "source_expired"
			case errors.Is(err, media.ErrVideoTransferIdle):
				reason = "download_idle"
			case errors.Is(err, media.ErrVideoTransferBudget), errors.Is(err, context.DeadlineExceeded), errors.Is(attemptErr, context.DeadlineExceeded):
				reason = "download_timeout"
			case errors.Is(err, context.Canceled), errors.Is(attemptErr, context.Canceled):
				reason = "canceled"
			case errors.Is(err, tempassets.ErrQuota):
				reason = "storage_quota"
			case transferErr != nil:
				reason = "download_failed"
			}
			slog.WarnContext(ctx, "video cache attempt deferred", "job_id", job, "attempt", attemptNumber,
				"reason", reason, "elapsed_ms", time.Since(started).Milliseconds())
		}
		if errors.Is(err, upstreammedia.ErrVideoResultExpired) {
			return err
		}
		if err == nil {
			slog.InfoContext(ctx, "video cache stored", "job_id", job, "attempt", attemptNumber,
				"elapsed_ms", time.Since(started).Milliseconds(), "publish_ms", time.Since(downloadedAt).Milliseconds())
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
