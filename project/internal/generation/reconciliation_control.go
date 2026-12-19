package generation

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"log/slog"
	"sync"
	"time"

	"ai-drama-studio-server/internal/workermetrics"
)

const manualReconciliationCooldown = 5 * time.Second

// ReconciliationController owns the single in-process reconciliation loop and
// accepts bounded operator requests without creating parallel schedulers.
type ReconciliationController struct {
	service *Service
	logger  *slog.Logger
	monitor *workermetrics.Reconciliation
	runner  func(context.Context, <-chan time.Time)
	manual  chan time.Time
	restart chan struct{}

	mu          sync.Mutex
	started     bool
	restarting  bool
	lastTrigger time.Time
	accepted    map[string]string
	acceptedKey []string
	closed      bool
}

func NewReconciliationController(service *Service, logger *slog.Logger, monitor *workermetrics.Reconciliation) *ReconciliationController {
	return &ReconciliationController{
		service: service, logger: logger, monitor: monitor,
		manual: make(chan time.Time, 1), restart: make(chan struct{}, 1),
		accepted: make(map[string]string),
	}
}

func (c *ReconciliationController) TriggerReconciliation(idempotencyKey string) bool {
	return c.acceptRequest("run", idempotencyKey)
}

func (c *ReconciliationController) RestartReconciliation(idempotencyKey string) bool {
	return c.acceptRequest("restart", idempotencyKey)
}

func (c *ReconciliationController) acceptRequest(action, idempotencyKey string) bool {
	if c == nil {
		return false
	}
	digest := sha256.Sum256([]byte(idempotencyKey))
	idempotencyKey = hex.EncodeToString(digest[:])
	c.mu.Lock()
	defer c.mu.Unlock()
	if previous, ok := c.accepted[idempotencyKey]; ok {
		return previous == action
	}
	if c.closed || !c.started || c.restarting || action == "run" && time.Since(c.lastTrigger) < manualReconciliationCooldown {
		return false
	}
	accepted := false
	if action == "restart" {
		select {
		case c.restart <- struct{}{}:
			c.restarting = true
			c.lastTrigger = time.Now()
			c.monitor.SetControlState(true, true)
			accepted = true
		default:
		}
	} else if action == "run" {
		select {
		case c.manual <- time.Now():
			c.lastTrigger = time.Now()
			accepted = true
		default:
		}
	}
	if !accepted {
		return false
	}
	c.accepted[idempotencyKey] = action
	c.acceptedKey = append(c.acceptedKey, idempotencyKey)
	if len(c.acceptedKey) > 256 {
		delete(c.accepted, c.acceptedKey[0])
		c.acceptedKey = c.acceptedKey[1:]
	}
	return true
}

// Run is the only owner of the worker lifecycle. A restart waits for the old
// loop (including its bounded worker pool) to exit before a replacement starts.
func (c *ReconciliationController) Run(ctx context.Context) {
	if c == nil || c.runner == nil && (c.service == nil || c.service.DB == nil) {
		if c != nil {
			c.monitor.SetControlState(false, false)
		}
		return
	}
	defer func() {
		c.mu.Lock()
		c.closed = true
		c.started, c.restarting = false, false
		c.mu.Unlock()
		c.monitor.SetControlState(false, false)
	}()
	c.mu.Lock()
	if c.started || c.closed {
		c.mu.Unlock()
		return
	}
	c.started, c.restarting = true, false
	c.mu.Unlock()
	c.monitor.SetControlState(true, false)
	var workerCtx context.Context
	var cancelWorker context.CancelFunc
	var done chan struct{}
	start := func() {
		workerCtx, cancelWorker = context.WithCancel(ctx)
		done = make(chan struct{})
		go func() {
			defer close(done)
			if c.runner != nil {
				c.runner(workerCtx, c.manual)
			} else {
				c.service.runMonitoredReconciliation(workerCtx, c.logger, c.monitor, c.manual)
			}
		}()
	}
	start()
	defer cancelWorker()

	for {
		select {
		case <-ctx.Done():
			cancelWorker()
			<-done
			return
		case <-done:
			cancelWorker()
			return
		case _, ok := <-c.restart:
			if !ok {
				cancelWorker()
				<-done
				return
			}
			cancelWorker()
			<-done
			if ctx.Err() != nil {
				return
			}
			start()
			c.mu.Lock()
			c.restarting = false
			c.mu.Unlock()
			c.monitor.SetControlState(true, false)
		}
	}
}
