package textstream

import (
	"bytes"
	"context"
	"encoding/json"
	"strings"
)

type streamAcceptedKey struct{}

// WithStreamAccepted observes the first accepted, non-terminal generation
// event, before transport output is projected into the downstream protocol.
func WithStreamAccepted(ctx context.Context, accepted func()) context.Context {
	return context.WithValue(ctx, streamAcceptedKey{}, accepted)
}

func observeStreamProgress(ctx context.Context, emit func([]byte) error) func([]byte) error {
	accepted, _ := ctx.Value(streamAcceptedKey{}).(func())
	if accepted == nil {
		return emit
	}
	return func(frame []byte) error {
		if accepted != nil && streamAcceptanceEvent(frame) {
			accepted()
			accepted = nil
		}
		return emit(frame)
	}
}

// Only called by adapters after validation. Ignore keepalives, usage-only
// events and stream terminators; none signals that generation is in progress.
func streamAcceptanceEvent(frame []byte) bool {
	var data []byte
	for _, raw := range bytes.Split(frame, []byte{'\n'}) {
		if value, ok := bytes.CutPrefix(bytes.TrimSuffix(raw, []byte{'\r'}), []byte("data:")); ok {
			if len(data) != 0 {
				data = append(data, '\n')
			}
			data = append(data, bytes.TrimPrefix(value, []byte{' '})...)
		}
	}
	var event struct {
		Type    string `json:"type"`
		Choices []struct {
			Delta map[string]json.RawMessage `json:"delta"`
		} `json:"choices"`
		Candidates []json.RawMessage `json:"candidates"`
	}
	if len(data) == 0 || data[0] == '[' || json.Unmarshal(data, &event) != nil {
		return false
	}
	for _, choice := range event.Choices {
		if len(choice.Delta) != 0 {
			return true
		}
	}
	return len(event.Candidates) > 0 || event.Type == "message_start" || event.Type == "response.created" ||
		event.Type == "response.in_progress" || strings.HasPrefix(event.Type, "response.output_")
}
