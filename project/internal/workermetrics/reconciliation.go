// Package workermetrics exposes in-process health of the actual reconciliation
// loop. It neither guesses cluster membership nor changes task dispatch.
package workermetrics

import (
	"sync"
	"time"
)

const maxHeartbeatAge = 65 * time.Second

type Snapshot struct {
	Workers          []PoolSnapshot `json:"workers,omitempty"`
	Scope            string         `json:"scope"`
	Kind             string         `json:"kind"`
	State            string         `json:"state"`
	HeartbeatAt      time.Time      `json:"heartbeat_at,omitzero"`
	Active           int            `json:"active"`
	RateLimited      uint64         `json:"rate_limited,omitempty"`
	ControlAvailable bool           `json:"control_available"`
	Restarting       bool           `json:"restarting"`
	LastError        *LastError     `json:"last_error"`
	Lanes            []Snapshot     `json:"lanes,omitempty"` // Local lane snapshots; controls stay on the parent.
}

type PoolSnapshot struct {
	Kind     string `json:"kind"`
	Capacity int    `json:"capacity"`
	Active   int    `json:"active"`
}

type LaneKind string

const (
	LaneDispatch LaneKind = "generation_dispatch"
	LaneDelivery LaneKind = "delivery_query"
	LaneDeadline LaneKind = "delivery_deadline"
	LaneBilling  LaneKind = "regular_settlement"
	LaneAudit    LaneKind = "ledger_audit"
)

var lanesInOrder = [...]LaneKind{LaneDispatch, LaneDelivery, LaneDeadline, LaneBilling, LaneAudit}

type LastError struct {
	Code        ErrorCode `json:"code"`
	OccurredAt  time.Time `json:"occurred_at"`
	RecoveredAt time.Time `json:"recovered_at,omitzero"`
}

type ErrorCode string

const (
	ErrorScanFailed                ErrorCode = "reconciliation_scan_failed"
	ErrorSubmissionTimeoutScan     ErrorCode = "submission_timeout_scan_failed"
	ErrorSubmissionTimeoutFinalize ErrorCode = "submission_timeout_finalize_failed"
	ErrorUpstreamScopeUnavailable  ErrorCode = "upstream_scope_unavailable"
	ErrorLedgerHTTPStatus          ErrorCode = "ledger_http_status"
	ErrorReconciliationPending     ErrorCode = "reconciliation_pending"
	ErrorWorkerTaskFailed          ErrorCode = "worker_task_failed"
)

type Reconciliation struct {
	mu               sync.RWMutex
	heartbeat        time.Time
	started          bool
	active           int
	rateLimited      uint64
	lastRateLog      time.Time
	controlAvailable bool
	restarting       bool
	lastError        *LastError
	kind             LaneKind
	lanes            map[LaneKind]*Reconciliation
	pools            map[string]PoolSnapshot
}

func (w *Reconciliation) ConfigurePool(kind string, capacity int) {
	if w == nil {
		return
	}
	w.mu.Lock()
	defer w.mu.Unlock()
	if w.pools == nil {
		w.pools = make(map[string]PoolSnapshot)
	}
	if capacity <= 0 {
		delete(w.pools, kind)
		return
	}
	w.pools[kind] = PoolSnapshot{Kind: kind, Capacity: capacity}
}

func (w *Reconciliation) PoolTask(kind string, delta int) {
	if w == nil {
		return
	}
	w.mu.Lock()
	defer w.mu.Unlock()
	if p, ok := w.pools[kind]; ok {
		p.Active += delta
		w.pools[kind] = p
	}
}

// RecordRateLimit counts upstream HTTP 429 responses on this local lane.
// Return a logging signal at most once per minute to bound log volume.
func (w *Reconciliation) RecordRateLimit(now time.Time) (uint64, bool) {
	if w == nil {
		return 0, false
	}
	w.mu.Lock()
	defer w.mu.Unlock()
	w.rateLimited++
	logNow := w.lastRateLog.IsZero() || now.Sub(w.lastRateLog) >= time.Minute
	if logNow {
		w.lastRateLog = now
	}
	return w.rateLimited, logNow
}

// Lane returns one independently synchronized monitor. Only the legacy
// aggregate carries controls, whose scope excludes the dispatch worker.
func (w *Reconciliation) Lane(kind LaneKind) *Reconciliation {
	if w == nil {
		return nil
	}
	for _, known := range lanesInOrder {
		if known == kind {
			w.mu.Lock()
			defer w.mu.Unlock()
			if w.kind != "" {
				return nil
			}
			if w.lanes == nil {
				w.lanes = make(map[LaneKind]*Reconciliation)
			}
			if w.lanes[kind] == nil {
				w.lanes[kind] = &Reconciliation{kind: kind}
			}
			return w.lanes[kind]
		}
	}
	return nil
}

func (w *Reconciliation) Beat(now time.Time, busy bool) {
	if w == nil {
		return
	}
	w.mu.Lock()
	w.started, w.heartbeat = true, now.UTC()
	w.active = 0
	if busy {
		w.active = 1
	}
	w.mu.Unlock()
}

// Heartbeat records scheduler liveness without resetting concurrent work.
func (w *Reconciliation) Heartbeat(now time.Time) {
	if w == nil {
		return
	}
	w.mu.Lock()
	w.started, w.heartbeat = true, now.UTC()
	w.mu.Unlock()
}

func (w *Reconciliation) StartTask(now time.Time) {
	if w == nil {
		return
	}
	w.mu.Lock()
	w.started, w.heartbeat = true, now.UTC()
	w.active++
	w.mu.Unlock()
}

func (w *Reconciliation) FinishTask(now time.Time) {
	if w == nil {
		return
	}
	w.mu.Lock()
	w.heartbeat = now.UTC()
	if w.active > 0 {
		w.active--
	}
	w.mu.Unlock()
}

func (w *Reconciliation) Stop() {
	if w == nil {
		return
	}
	w.mu.Lock()
	w.started, w.active = false, 0
	w.mu.Unlock()
}

func (w *Reconciliation) SetControlState(available, restarting bool) {
	if w == nil {
		return
	}
	w.mu.Lock()
	w.controlAvailable, w.restarting = available, restarting
	w.mu.Unlock()
}

// RecordError stores only a predefined category, never arbitrary error text.
func (w *Reconciliation) RecordError(code ErrorCode, now time.Time) {
	if w == nil {
		return
	}
	switch code {
	case ErrorScanFailed, ErrorSubmissionTimeoutScan, ErrorSubmissionTimeoutFinalize,
		ErrorUpstreamScopeUnavailable, ErrorLedgerHTTPStatus, ErrorReconciliationPending, ErrorWorkerTaskFailed:
	default:
		return
	}
	w.mu.Lock()
	w.lastError = &LastError{Code: code, OccurredAt: now.UTC()}
	w.mu.Unlock()
}

// ScanRecovered acknowledges only the matching error, on a successful re-scan.
func (w *Reconciliation) ScanRecovered(code ErrorCode, now time.Time) {
	if w == nil {
		return
	}
	w.mu.Lock()
	defer w.mu.Unlock()
	if w.lastError != nil && w.lastError.Code == code && w.lastError.RecoveredAt.IsZero() && !now.Before(w.lastError.OccurredAt) {
		w.lastError.RecoveredAt = now.UTC()
	}
}

func (w *Reconciliation) Read(now time.Time) Snapshot {
	out := Snapshot{Scope: "local_api", Kind: "reconciliation", State: "not_configured"}
	if w == nil {
		return out
	}
	w.mu.RLock()
	defer w.mu.RUnlock()
	if w.kind != "" {
		out.Kind = string(w.kind)
	}
	out.HeartbeatAt = w.heartbeat
	out.ControlAvailable = w.controlAvailable
	out.Restarting = w.restarting
	if w.lastError != nil {
		lastError := *w.lastError
		out.LastError = &lastError
	}
	out.Active = w.active
	out.RateLimited = w.rateLimited
	for _, kind := range []string{"processing", "billing", "processing_failed", "billing_failed"} {
		if pool, ok := w.pools[kind]; ok {
			out.Workers = append(out.Workers, pool)
		}
	}
	if len(w.lanes) != 0 {
		for _, kind := range lanesInOrder {
			lane := w.lanes[kind].Read(now)
			lane.Kind = string(kind)
			if kind != LaneDispatch && w.restarting && lane.State != "not_configured" {
				lane.State = "restarting"
			}
			if kind != LaneDispatch {
				out.Active += lane.Active
				out.RateLimited += lane.RateLimited
				if lane.HeartbeatAt.After(out.HeartbeatAt) {
					out.HeartbeatAt = lane.HeartbeatAt
				}
				if lane.LastError != nil && (out.LastError == nil || lane.LastError.OccurredAt.After(out.LastError.OccurredAt)) {
					out.LastError = lane.LastError
				}
			}
			out.Lanes = append(out.Lanes, lane)
		}
	}
	if !w.started {
		if w.restarting {
			out.State = "restarting"
		}
		return out
	}
	if w.restarting {
		out.State = "restarting"
	} else if now.Sub(out.HeartbeatAt) > maxHeartbeatAge || now.Before(out.HeartbeatAt) {
		out.State = "stale"
		if w.kind == "" {
			out.Active = 0 // Preserve the legacy aggregate's stale wire behavior.
		}
	} else if out.Active > 0 {
		out.State = "busy"
	} else {
		out.State = "idle"
	}
	return out
}
