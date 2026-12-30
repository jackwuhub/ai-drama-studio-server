// Package background schedules bounded maintenance work without overlapping
// executions of the same job. Independent jobs never block each other's ticks.
package background

import (
	"context"
	"sync"
	"time"
)

type Job struct {
	Interval time.Duration // zero runs once at startup
	Timeout  time.Duration
	Align    bool // align recurring runs to wall-clock interval boundaries
	Run      func(context.Context)
}

func Run(ctx context.Context, jobs ...Job) {
	type state struct {
		Job
		next time.Time
		busy bool
	}
	states := make([]state, 0, len(jobs))
	now := time.Now()
	for _, job := range jobs {
		if job.Run != nil {
			states = append(states, state{Job: job, next: now})
		}
	}
	var mu sync.Mutex
	var workers sync.WaitGroup
	defer workers.Wait()
	for ctx.Err() == nil {
		now = time.Now()
		var next time.Time
		mu.Lock()
		for i := range states {
			s := &states[i]
			if s.next.IsZero() {
				continue
			}
			if !s.next.After(now) {
				if !s.busy {
					s.busy = true
					job, index := s.Job, i
					workers.Add(1)
					go func() {
						defer workers.Done()
						work := ctx
						cancel := func() {}
						if job.Timeout > 0 {
							work, cancel = context.WithTimeout(ctx, job.Timeout)
						}
						defer cancel()
						job.Run(work)
						mu.Lock()
						states[index].busy = false
						mu.Unlock()
					}()
				}
				if s.Interval <= 0 {
					s.next = time.Time{}
				} else if s.Align {
					s.next = now.Truncate(s.Interval).Add(s.Interval)
				} else {
					s.next = now.Add(s.Interval)
				}
			}
			if !s.next.IsZero() && (next.IsZero() || s.next.Before(next)) {
				next = s.next
			}
		}
		mu.Unlock()
		if next.IsZero() {
			<-ctx.Done()
			return
		}
		timer := time.NewTimer(time.Until(next))
		select {
		case <-ctx.Done():
			timer.Stop()
			return
		case <-timer.C:
		}
	}
}
