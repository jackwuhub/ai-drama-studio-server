package httpapi

import (
	"log/slog"
	"strings"

	"ai-drama-studio-server/internal/generation"
	"github.com/gin-gonic/gin"
)

// Classify only the shape of rejected credentials. Never log header values.
func textAuthHeaderReason(c *gin.Context, protocol generation.TextProtocol) string {
	auth := c.Request.Header.Values("Authorization")
	keys := c.Request.Header.Values("X-Api-Key")
	switch {
	case len(auth) > 1 || len(keys) > 1:
		return "duplicate_auth_header"
	case len(auth) > 0 && len(keys) > 0:
		return "conflicting_auth_headers"
	case len(auth) == 0 && len(keys) == 0:
		return "missing_auth_header"
	case len(keys) > 0 && protocol != generation.TextAnthropic:
		return "unsupported_auth_header"
	case len(auth) > 0:
		scheme, _, ok := strings.Cut(auth[0], " ")
		if !ok || !strings.EqualFold(scheme, "Bearer") {
			return "invalid_auth_scheme"
		}
	}
	return "invalid_key_format"
}

func logTextAuthRejection(c *gin.Context, protocol generation.TextProtocol, requestID, reason string, formatValid bool) {
	// Ambiguous or missing headers do not identify a key to validate.
	var formatResult any
	if formatValid || reason == "invalid_key_format" {
		formatResult = formatValid
	}
	slog.InfoContext(c.Request.Context(), "text authentication rejected",
		"route", safeRoute(c), "protocol", string(protocol), "request_id", requestID,
		"reason", reason, "authorization_present", len(c.Request.Header.Values("Authorization")) > 0,
		"x_api_key_present", len(c.Request.Header.Values("X-Api-Key")) > 0,
		"key_format_valid", formatResult)
}
