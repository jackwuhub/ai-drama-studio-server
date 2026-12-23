package generation

import (
	"context"
	"time"
)

const (
	realtimeTextWait    = 3 * time.Second
	realtimeTextPending = 512 // per API process and provider quota bucket
)

// Only the head waiter per process polls the shared quota row. This queue
// keeps requests on their original connection and reserves no future slots.
type realtimeTextQueue struct {
	pending chan struct{}
	head    chan struct{}
}

func newRealtimeTextQueue(capacity int) *realtimeTextQueue {
	return &realtimeTextQueue{pending: make(chan struct{}, capacity), head: make(chan struct{}, 1)}
}

func (s *Service) realtimeTextQueue(bucket string) *realtimeTextQueue {
	if queue, ok := s.realtimeTextQueues.Load(bucket); ok {
		return queue.(*realtimeTextQueue)
	}
	queue, _ := s.realtimeTextQueues.LoadOrStore(bucket, newRealtimeTextQueue(realtimeTextPending))
	return queue.(*realtimeTextQueue)
}

func (q *realtimeTextQueue) wait(work, caller context.Context, budget time.Duration, attempt func(context.Context) (time.Duration, error)) error {
	if err := caller.Err(); err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(work, budget)
	defer cancel()
	stop := context.AfterFunc(caller, cancel)
	defer stop()
	retryAfter := time.Second
	stopped := func() error {
		if err := caller.Err(); err != nil {
			return err
		}
		if err := work.Err(); err != nil {
			return err
		}
		return &TextQuotaError{RetryAfter: retryAfter}
	}
	select {
	case q.pending <- struct{}{}:
		defer func() { <-q.pending }()
	default:
		return stopped()
	}
	select {
	case q.head <- struct{}{}:
		defer func() { <-q.head }()
	case <-ctx.Done():
		return stopped()
	}
	for {
		if ctx.Err() != nil || caller.Err() != nil {
			return stopped()
		}
		delay, err := attempt(ctx)
		if ctx.Err() != nil || caller.Err() != nil {
			return stopped()
		}
		if err != nil {
			return ErrServiceUnavailable
		}
		if delay == 0 {
			return nil
		}
		retryAfter = delay
		deadline, _ := ctx.Deadline()
		if delay >= time.Until(deadline) {
			return stopped()
		}
		timer := time.NewTimer(delay)
		select {
		case <-timer.C:
		case <-ctx.Done():
			timer.Stop()
			return stopped()
		}
	}
}
