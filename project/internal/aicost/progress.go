package aicost

import (
	"bytes"
	"encoding/json"
	"math"
)

// parseProgress reads only the task envelope's numeric progress field, in
// percentage points (0..100), as documented by AICost's unified video API.
// Image tasks may omit it. Neither progress_text nor status is a substitute;
// a fractional value such as 0.5 means 0.5%, not 50%.
// Invalid optional telemetry is ignored so it cannot block a valid result or
// settlement. The surrounding task envelope still requires valid JSON.
func parseProgress(raw json.RawMessage) (*float64, error) {
	raw = bytes.TrimSpace(raw)
	if len(raw) == 0 || bytes.Equal(raw, []byte("null")) {
		return nil, nil
	}
	var value float64
	if json.Unmarshal(raw, &value) != nil || math.IsNaN(value) || math.IsInf(value, 0) || value < 0 || value > 100 {
		return nil, nil
	}
	return &value, nil
}
