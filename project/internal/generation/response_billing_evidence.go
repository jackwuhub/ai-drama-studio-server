package generation

import (
	"context"
	"encoding/json"
	"log/slog"

	"ai-drama-studio-server/internal/textstream"
)

type VerifiedTextUpstreamError struct{ Code string }

func (*VerifiedTextUpstreamError) Error() string { return "upstream rejected the text generation" }

// Do not infer zero from omitted cache fields on response-priced contracts.
// The existing normalizer validates counts and alias consistency separately.
func explicitResponseCacheUsage(result textstream.Result) bool {
	if result.Usage == nil {
		return false
	}
	var payload struct {
		Details struct {
			Read     *uint64 `json:"cached_tokens"`
			Write    *uint64 `json:"cache_write_tokens"`
			Creation *uint64 `json:"cached_creation_tokens"`
		} `json:"prompt_tokens_details"`
	}
	return json.Unmarshal(result.Usage.Raw, &payload) == nil && payload.Details.Read != nil &&
		(payload.Details.Write != nil || payload.Details.Creation != nil)
}

func logTextBillingEvidence(ctx context.Context, d dispatchRecord, wire string, result textstream.Result) {
	fields := []any{"job_id", d.JobID, "upstream_request_id", d.RequestID, "model", d.Model,
		"wire", wire, "complete", result.Complete, "upstream_http_status", result.HTTPStatus,
		"has_usage", result.Usage != nil, "explicit_cache_usage", explicitResponseCacheUsage(result)}
	if result.Usage != nil {
		fields = append(fields, "input_tokens", result.Usage.PromptTokens, "output_tokens", result.Usage.CompletionTokens, "total_tokens", result.Usage.TotalTokens)
	}
	slog.DebugContext(ctx, "upstream text billing evidence", fields...)
}
