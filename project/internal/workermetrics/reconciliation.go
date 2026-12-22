// Package workermetrics exposes in-process health of the actual reconciliation
// loop. It neither guesses cluster membership nor changes task dispatch.
package workermetrics

import (
	"sync"
	"time"
)

const maxHeartbeatAge = 65 * time.Second

type Snapshot struct {
	Scope            string     `json:"scope"`
	Kind             string     `json:"kind"`
	State            string     `json:"state"`
	HeartbeatAt      time.Time  `json:"heartbeat_at,omitzero"`
	Active           int        `json:"active"`
	ControlAvailable bool       `json:"control_available"`
	Restarting       bool       `json:"restarting"`
	LastError        *LastError `json:"last_error"`
}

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
)

type Reconciliation struct {
	mu               sync.RWMutex
	heartbeat        time.Time
	started          bool
	active           int
	controlAvailable bool
	restarting       bool
	lastError        *LastError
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
		ErrorUpstreamScopeUnavailable, ErrorLedgerHTTPStatus, ErrorReconciliationPending:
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
	out.HeartbeatAt = w.heartbeat
	out.ControlAvailable = w.controlAvailable
	out.Restarting = w.restarting
	if w.lastError != nil {
		lastError := *w.lastError
		out.LastError = &lastError
	}
	if !w.started {
		if w.restarting {
			out.State = "restarting"
		}
		return out
	}
	if w.restarting {
		out.State = "restarting"
	} else if now.Sub(w.heartbeat) > maxHeartbeatAge || now.Before(w.heartbeat) {
		out.State = "stale"
	} else if w.active > 0 {
		out.State, out.Active = "busy", w.active
	} else {
		out.State = "idle"
	}
	return out
}
