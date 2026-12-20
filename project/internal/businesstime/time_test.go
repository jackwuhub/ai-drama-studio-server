package businesstime

import (
	"testing"
	"time"
)

func TestUTCPlusEightMonthBoundary(t *testing.T) {
	at := time.Date(2026, 12, 31, 16, 0, 0, 0, time.UTC)
	if got := Format(at); got != "2027-01-01 00:00:00" {
		t.Fatalf("formatted time = %s", got)
	}
	start, end := Month(at)
	if !start.Equal(at) || end.UTC().Format(time.RFC3339) != "2027-01-31T16:00:00Z" {
		t.Fatalf("wrong new month: %s to %s", start, end)
	}
	_, previousEnd := Month(at.Add(-time.Nanosecond))
	if !previousEnd.Equal(start) {
		t.Fatalf("month boundary has a gap: %s and %s", previousEnd, start)
	}
}
