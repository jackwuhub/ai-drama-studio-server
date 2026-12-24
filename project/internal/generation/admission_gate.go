package generation

import (
	"context"
	"log/slog"
	"sync"
	"sync/atomic"
	"time"
)

// admissionGate keeps requests for one wallet from occupying many pool
// connections while waiting for the same database lock. Database locks still
// enforce correctness across API processes and against other wallet writers.
type admissionGate struct {
	mu      sync.Mutex
	users   map[string]*admissionSlot
	lastLog atomic.Int64
}

type admissionSlot struct {
	busy chan struct{}
	refs int
}

func (g *admissionGate) acquire(ctx context.Context, user string) (func(), time.Duration, error) {
	start := time.Now()
	if err := ctx.Err(); err != nil {
		return nil, 0, err
	}
	g.mu.Lock()
	if g.users == nil {
		g.users = make(map[string]*admissionSlot)
	}
	slot := g.users[user]
	if slot == nil {
		slot = &admissionSlot{busy: make(chan struct{}, 1)}
		g.users[user] = slot
	}
	slot.refs++
	g.mu.Unlock()
	drop := func() {
		g.mu.Lock()
		slot.refs--
		if slot.refs == 0 {
			delete(g.users, user)
		}
		g.mu.Unlock()
	}
	select {
	case slot.busy <- struct{}{}:
		if err := ctx.Err(); err != nil {
			<-slot.busy
			drop()
			return nil, time.Since(start), err
		}
		var once sync.Once
		return func() {
			once.Do(func() {
				<-slot.busy
				drop()
			})
		}, time.Since(start), nil
	case <-ctx.Done():
		drop()
		return nil, time.Since(start), ctx.Err()
	}
}

// Rate-limit slow admission logs for this process. No user or request data is
// included, and upstream generation time is outside the measured transaction.
func (g *admissionGate) observe(capability string, wait, transaction time.Duration) {
	if wait < 100*time.Millisecond && transaction < 100*time.Millisecond {
		return
	}
	now := time.Now().UnixNano()
	last := g.lastLog.Load()
	if now-last < int64(10*time.Second) || !g.lastLog.CompareAndSwap(last, now) {
		return
	}
	slog.Info("generation admission slow", "capability", capability,
		"wait_ms", wait.Milliseconds(), "transaction_ms", transaction.Milliseconds())
}

// Limit concurrent shared-lock admissions so a burst leaves pool capacity
// for settlement and other API work. Waiting requests hold no connection.
type parallelAdmissionGate struct {
	once  sync.Once
	slots chan struct{}
}

func (g *parallelAdmissionGate) acquire(ctx context.Context) (func(), time.Duration, error) {
	start := time.Now()
	g.once.Do(func() { g.slots = make(chan struct{}, 12) })
	select {
	case g.slots <- struct{}{}:
		if err := ctx.Err(); err != nil {
			<-g.slots
			return nil, time.Since(start), err
		}
		var once sync.Once
		return func() { once.Do(func() { <-g.slots }) }, time.Since(start), nil
	case <-ctx.Done():
		return nil, time.Since(start), ctx.Err()
	}
}
