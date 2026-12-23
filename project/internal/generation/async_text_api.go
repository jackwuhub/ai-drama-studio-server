package generation

import "time"

// Public batch shapes intentionally omit input, routing and billing evidence.
type AsyncTextAdmission struct {
	TaskID   string `json:"task_id"`
	Replayed bool   `json:"replayed,omitempty"`
}

type AsyncTextTaskStatus struct {
	TaskID          string     `json:"task_id"`
	Status          string     `json:"status"`
	QueuedAt        time.Time  `json:"queued_at"`
	FailureCode     string     `json:"failure_code,omitempty"`
	Delivered       bool       `json:"delivered"`
	ResultState     string     `json:"result_state"`
	QueueExpiresAt  time.Time  `json:"queue_expires_at"`
	FailedAt        *time.Time `json:"failed_at,omitempty"`
	DeliveredAt     *time.Time `json:"delivered_at,omitempty"`
	ResultExpiresAt *time.Time `json:"result_expires_at,omitempty"`
}

type AsyncTextTaskResult struct {
	TaskID    string    `json:"task_id"`
	Text      string    `json:"text"`
	ExpiresAt time.Time `json:"expires_at"`
}
