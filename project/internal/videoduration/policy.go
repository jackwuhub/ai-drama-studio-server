// Package videoduration defines the shared platform policy for generated-video
// request lengths. A model can still publish narrower parameters if its
// explicitly verified contract requires them.
package videoduration

const (
	MinimumSeconds = 5
	MaximumSeconds = 15
	TestSeconds    = 5
	PolicyVersion  = "request-seconds-5-15-v1"
)

func Valid(seconds int) bool { return seconds >= MinimumSeconds && seconds <= MaximumSeconds }

// TestSecondsForRange chooses the shared test duration from a stored contract.
// It fails closed when the contract has no overlap with the common 5–15s range.
func TestSecondsForRange(minimum, maximum uint64) (uint64, bool) {
	if maximum == 0 || minimum > maximum {
		return 0, false
	}
	if minimum == maximum {
		return minimum, true
	}
	if minimum < MinimumSeconds {
		minimum = MinimumSeconds
	}
	if maximum > MaximumSeconds {
		maximum = MaximumSeconds
	}
	if minimum > maximum {
		return 0, false
	}
	return minimum, true
}
