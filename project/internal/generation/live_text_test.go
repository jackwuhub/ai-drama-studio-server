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

func TestLiveImageContinuesAfterCallerDisconnects(t *testing.T) {
	caller, disconnect := context.WithCancel(t.Context())
	work, stop := (&Service{}).liveImageContext(caller, dispatchRecord{Capability: "image_generation"})
	defer stop()
	disconnect()
	if _, hasDeadline := work.Deadline(); hasDeadline {
		t.Fatal("image generation has a fixed deadline")
	}
	if err := work.Err(); err != nil {
		t.Fatalf("caller disconnection canceled image generation: %v", err)
	}
	stop()
	if work.Err() == nil {
		t.Fatal("image work did not stop when explicitly canceled")
	}
}
