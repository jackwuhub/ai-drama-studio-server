package generation

import (
	"context"
	"testing"
	"time"
)

func TestLiveTextWaitsForConnectionAndDrainsOnDisconnect(t *testing.T) {
	caller, disconnect := context.WithCancel(t.Context())
	defer disconnect()
	const drain = 25 * time.Millisecond
	work, stop := newLiveTextContext(caller, drain)
	defer stop()
	if _, hasDeadline := work.Deadline(); hasDeadline {
		t.Fatal("connected text work has a fixed deadline")
	}
	select {
	case <-work.Done():
		t.Fatal("connected caller lost its original request")
	case <-time.After(2 * drain):
	}
	disconnect()
	select {
	case <-work.Done():
	case <-time.After(time.Second):
		t.Fatal("disconnected caller left upstream work running indefinitely")
	}
}
