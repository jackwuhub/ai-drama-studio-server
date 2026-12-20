package aicost

import (
	"encoding/json"
	"strings"
)

func mediaFailureStatus(status string) bool {
	switch strings.ToLower(status) {
	case "failed", "failure", "error", "rejected", "content_filter", "cancelled", "canceled":
		return true
	}
	return false
}

// Never trust arbitrary provider codes or free-form messages: either may
// contain prompt fragments, credentials, or signed URLs.
func mediaFailureCode(raw json.RawMessage) string {
	var detail struct {
		Code string `json:"code"`
	}
	if json.Unmarshal(raw, &detail) != nil {
		return ""
	}
	return SafeMediaFailureCode(detail.Code)
}

// SafeMediaFailureCode validates codes again at the diagnostics boundary.
func SafeMediaFailureCode(code string) string {
	switch code {
	case "content_policy_violation", "content_filter", "invalid_request_error", "invalid_parameter",
		"model_not_found", "insufficient_quota", "rate_limit_exceeded", "server_error":
		return code
	}
	return ""
}
