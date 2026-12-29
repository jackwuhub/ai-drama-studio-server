package generation

import (
	"encoding/json"
	"math"

	"ai-drama-studio-server/internal/pricing"
	"ai-drama-studio-server/internal/textstream"
)

// Match each emitted usage field without treating billing metadata as proof
// of delivery. The caller has already checked protocol completion.
func matchObservedText(o *observedGeneration, u *textstream.Usage, rule pricing.Rule) {
	o.ResponseTokensMatched = true
	o.UsageUnavailable = true
	if u == nil {
		return
	}
	if !u.PromptMissing && !u.CompletionMissing && !validTextUsageTotals(u) {
		return
	}
	if !u.PromptMissing && u.PromptTokens >= 0 {
		o.InputTokens = &u.PromptTokens
		n := uint64(u.PromptTokens)
		o.TokenTierInput = &n
	}
	if !u.CompletionMissing && u.CompletionTokens >= 0 {
		o.OutputTokens = &u.CompletionTokens
		o.Usage.Output = uint64(*o.OutputTokens)
		o.UsageUnavailable = false
	}
	var envelope map[string]json.RawMessage
	_ = json.Unmarshal(u.Raw, &envelope)
	var prompt map[string]json.RawMessage
	_ = json.Unmarshal(envelope["prompt_tokens_details"], &prompt)
	miss, missOK, missInvalid := cacheCounter(envelope["prompt_cache_miss_tokens"])
	var expectedRead *uint64
	if missOK && u.UncachedPrompt == nil && o.InputTokens != nil {
		input := uint64(*o.InputTokens)
		if miss > input {
			missInvalid = true
		} else {
			n := input - miss
			expectedRead = &n
		}
	}
	// The lifetime breakdown, when complete, independently totals cache writes.
	expectedWrite, breakdownInvalid := cacheWriteBreakdown(prompt["cache_write_tokens_details"])
	read, readOK, readInvalid := resolveCacheCounter(expectedRead, prompt["cached_tokens"], envelope["prompt_cache_hit_tokens"])
	write, writeOK, writeInvalid := resolveCacheCounter(expectedWrite, prompt["cache_write_tokens"], prompt["cache_creation_tokens"], prompt["cached_creation_tokens"])
	if readInvalid || writeInvalid || missInvalid || breakdownInvalid {
		// Conflicting counters cannot establish a reliable charge.
		o.UsageUnavailable = true
		return
	}
	if u.UncachedPrompt == nil && o.InputTokens != nil {
		input := uint64(*o.InputTokens)
		if read > input || write > input || read > input-write {
			o.UsageUnavailable = true
			return
		}
		// Missing cache fields contribute zero.
		o.Usage.UncachedInput = input - read - write
		o.UsageUnavailable = false
	} else if u.UncachedPrompt != nil && *u.UncachedPrompt >= 0 {
		o.Usage.UncachedInput = uint64(*u.UncachedPrompt)
		o.UsageUnavailable = false
	}
	o.Usage.CacheRead, o.Usage.CacheWrite = read, write
	o.UsageUnavailable = o.UsageUnavailable && !readOK && !writeOK
}

func cacheCounter(raw json.RawMessage) (count uint64, present, invalid bool) {
	if len(raw) == 0 || string(raw) == "null" {
		return 0, false, false
	}
	if err := json.Unmarshal(raw, &count); err != nil || count > math.MaxInt64 {
		return 0, false, true
	}
	return count, true, false
}

// Count a dimension once, using the largest reported or derived count.
func resolveCacheCounter(expected *uint64, fields ...json.RawMessage) (count uint64, present, invalid bool) {
	for _, field := range fields {
		n, ok, bad := cacheCounter(field)
		if bad {
			return 0, false, true
		}
		if ok {
			if !present || n > count {
				count = n
			}
			present = true
		}
	}
	if expected != nil && (!present || *expected > count) {
		count, present = *expected, true
	}
	return count, present, false
}

func cacheWriteBreakdown(raw json.RawMessage) (*uint64, bool) {
	if len(raw) == 0 || string(raw) == "null" {
		return nil, false
	}
	var details map[string]json.RawMessage
	if json.Unmarshal(raw, &details) != nil {
		return nil, true
	}
	short, shortOK, shortBad := cacheCounter(details["ttl_30m_tokens"])
	long, longOK, longBad := cacheCounter(details["ttl_12h_tokens"])
	if shortBad || longBad || short > math.MaxInt64-long {
		return nil, true
	}
	if !shortOK || !longOK {
		return nil, false
	}
	total := short + long
	return &total, false
}

func responseTokensBillable(o observedGeneration, checkLegacyPartition bool) bool {
	if o.UsageUnavailable {
		return false
	}
	if o.ResponseTokensMatched {
		return true
	}
	return o.InputTokens != nil && o.OutputTokens != nil && *o.InputTokens >= 0 && *o.OutputTokens >= 0 &&
		(!checkLegacyPartition || matchesResponseTokenUsage(o.Usage, uint64(*o.InputTokens), uint64(*o.OutputTokens)))
}
