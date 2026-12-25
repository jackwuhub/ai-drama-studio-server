package generation

import (
	"context"
	"log/slog"
	"time"
)

const liveTextHeartbeatInterval = time.Minute
const disconnectedTextDrain = 3 * time.Minute

// A connected caller does not give the generation a fixed response deadline.
// After disconnection, briefly keep reading the original request for billing
// evidence before handing uncertainty to reconciliation. Never resubmit it.
func newLiveTextContext(ctx context.Context, drain time.Duration) (context.Context, context.CancelFunc) {
	work, cancel := context.WithCancel(context.WithoutCancel(ctx))
	stop := context.AfterFunc(ctx, func() {
		timer := time.NewTimer(drain)
		defer timer.Stop()
		select {
		case <-timer.C:
			cancel()
		case <-work.Done():
		}
	})
	return work, func() { stop(); cancel() }
}

func (s *Service) liveTextContext(ctx context.Context, d dispatchRecord) (context.Context, context.CancelFunc) {
	work, cancel := newLiveTextContext(ctx, disconnectedTextDrain)
	s.touchLiveWhileWaiting(work, d)
	return work, cancel
}

// Image results are stored for later retrieval, even when the caller leaves.
func (s *Service) liveImageContext(ctx context.Context, d dispatchRecord) (context.Context, context.CancelFunc) {
	work, cancel := context.WithCancel(context.WithoutCancel(ctx))
	s.touchLiveWhileWaiting(work, d)
	return work, cancel
}

func (s *Service) touchLiveWhileWaiting(work context.Context, d dispatchRecord) {
	go func() {
		ticker := time.NewTicker(liveTextHeartbeatInterval)
		defer ticker.Stop()
		for {
			select {
			case <-work.Done():
				return
			case <-ticker.C:
				beat, stop := context.WithTimeout(work, 2*time.Second)
				err := s.updateDispatch(beat, func(r repository) error { return r.touchLiveDispatch(beat, d) })
				stop()
				if err != nil && work.Err() == nil {
					slog.WarnContext(work, "live generation heartbeat not persisted", "job_id", d.JobID)
				}
			}
		}
	}()
}
