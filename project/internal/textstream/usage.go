package textstream

import (
	"bytes"
	"encoding/json"
	"math"
	"slices"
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
	inputs := usageAliases(fields["prompt_tokens"], fields["input_tokens"])
	outputs := usageAliases(fields["completion_tokens"], fields["output_tokens"])
	var input, output *int64
	if len(inputs) != 0 {
		input = &inputs[len(inputs)-1]
	}
	if len(outputs) != 0 {
		output = &outputs[len(outputs)-1]
	}
	total := fields["total_tokens"]
	if len(inputs) > 1 || len(outputs) > 1 {
		// The selected counts may disagree with the reported total.
		total = nil
	}
	u := newUsage(input, output, total)
	if u != nil {
		u.Raw = raw
	}
	return u
}

func usageAliases(fields ...json.RawMessage) []int64 {
	var counts []int64
	for _, field := range fields {
		n := usageCounter(field)
		if n == nil {
			continue
		}
		duplicate := false
		for _, count := range counts {
			if count == *n {
				duplicate = true
				break
			}
		}
		if !duplicate {
			counts = append(counts, *n)
		}
	}
	// Keep the largest reported count for each item.
	slices.Sort(counts)
	return counts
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
