package generation

import (
	"testing"
	"time"
)

func TestQuotaSpacingRoundsUpToDatabasePrecision(t *testing.T) {
	for _, count := range []int64{7, 180, 199, 200, 9999, 10000} {
		spacing := time.Duration((int64(time.Minute) + count - 1) / count)
		micros := quotaSpacingMicros(spacing)
		if micros*count < time.Minute.Microseconds() || time.Duration(micros)*time.Microsecond-spacing >= time.Microsecond {
			t.Fatalf("limit %d: unsafe spacing %dµs, requested %s", count, micros, spacing)
		}
	}
}
