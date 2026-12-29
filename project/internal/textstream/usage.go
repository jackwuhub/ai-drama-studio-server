package textstream

import (
	"bytes"
	"encoding/json"
	"math"
)

func usageCounter(raw json.RawMessage) *int64 {
	var n *int64
	if json.Unmarshal(raw, &n) != nil || n == nil || *n < 0 {
		return nil
	}
	return n
}

func newUsage(prompt, output *int64, totalRaw json.RawMessage) *Usage {
	u := &Usage{PromptMissing: prompt == nil, CompletionMissing: output == nil}
	if prompt != nil {
		u.PromptTokens = *prompt
	}
	if output != nil {
		u.CompletionTokens = *output
	}
	if prompt != nil && output != nil {
		if *prompt > math.MaxInt64-*output {
			return nil
		}
		u.TotalTokens = *prompt + *output
	}
	if reported := usageCounter(totalRaw); reported != nil {
		if u.PromptTokens > *reported || u.CompletionTokens > *reported ||
			prompt != nil && output != nil && u.TotalTokens != *reported {
			return nil
		}
	}
	return u
}

// ChatUsage extracts optional billing evidence without making it a condition
// of delivering a valid completion.
func ChatUsage(raw json.RawMessage) *Usage {
	var fields map[string]json.RawMessage
	if json.Unmarshal(raw, &fields) != nil || fields == nil {
		return nil
	}
	u := newUsage(usageCounter(fields["prompt_tokens"]), usageCounter(fields["completion_tokens"]), fields["total_tokens"])
	if u != nil {
		u.Raw = raw
	}
	return u
}

func mergeChatUsage(current **Usage, conflict *bool, next *Usage) {
	if next == nil || *conflict {
		return
	}
	if *current == nil {
		*current = next
	} else if !bytes.Equal((*current).Raw, next.Raw) {
		*current, *conflict = nil, true
	}
}
