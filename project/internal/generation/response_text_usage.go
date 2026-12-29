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
	if rule.IsTwoRateToken() {
		// Use the original prompt count once. Cache details do not take part
		// in the two-field tariff.
		input := o.InputTokens
		if u.UncachedPrompt != nil { // Native Messages reports uncached input as input_tokens.
			input = u.UncachedPrompt
		}
		if input != nil && *input >= 0 {
			o.Usage.UncachedInput = uint64(*input)
			o.UsageUnavailable = false
		}
		return
	}
	var envelope struct {
		Prompt map[string]json.RawMessage `json:"prompt_tokens_details"`
	}
	_ = json.Unmarshal(u.Raw, &envelope)
	read, readOK, readInvalid := cacheCounter(envelope.Prompt["cached_tokens"])
	write, writeOK, writeInvalid := cacheCounter(envelope.Prompt["cache_write_tokens"])
	alias, aliasOK, aliasInvalid := cacheCounter(envelope.Prompt["cached_creation_tokens"])
	if writeInvalid || aliasInvalid {
		write, writeOK, writeInvalid = 0, false, true
	} else if !writeOK {
		write, writeOK = alias, aliasOK
	} else if aliasOK && alias != write {
		write, writeOK, writeInvalid = 0, false, true
	}
	if u.UncachedPrompt == nil && o.InputTokens != nil {
		input := uint64(*o.InputTokens)
		if read > input {
			read, readOK, readInvalid = 0, false, true
		}
		if write > input {
			write, writeOK, writeInvalid = 0, false, true
		}
		if read > input-write {
			read, write, readOK, writeOK, readInvalid, writeInvalid = 0, 0, false, false, true, true
		}
		// An aggregate input count without cache metadata cannot be
		// represented as uncached. Output and independent cache evidence
		// are still usable.
		if !readInvalid && !writeInvalid && (readOK || writeOK) {
			o.Usage.UncachedInput = input - read - write
			o.UsageUnavailable = false
		}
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
