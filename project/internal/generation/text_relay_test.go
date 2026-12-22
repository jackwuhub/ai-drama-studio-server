package generation

import (
	"context"
	"errors"
	"testing"
)

func TestTextRelayStartsProcessingOnlyAfterSuccessfulForward(t *testing.T) {
	for _, tc := range []struct {
		name        string
		bufferFirst bool
		writeFails  bool
		canceled    bool
		wantCalls   int
		wantRunning int
	}{
		{name: "direct stream", wantCalls: 3, wantRunning: 1},
		{name: "filtered first frame", bufferFirst: true, wantCalls: 3, wantRunning: 1},
		{name: "write error", writeFails: true, wantCalls: 1},
		{name: "downstream disconnected", canceled: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			if tc.canceled {
				cancel()
			}
			written, calls, running := -1, 0, 0
			relay := textRelay{
				ctx: ctx,
				emit: func(frame []byte) error {
					calls++
					if !tc.bufferFirst || calls != 1 {
						written = max(written, 0) + len(frame)
					}
					if tc.writeFails {
						return errors.New("write failed")
					}
					return nil
				},
				onForwarded: func() {
					if written <= 0 {
						t.Fatal("entered processing before forwarding")
					}
					running++
				},
			}
			if tc.bufferFirst || tc.writeFails {
				relay.bytesWritten = func() int { return written }
			}
			for i := range 3 {
				if err := relay.forward([]byte("data: {}\n\n")); err != nil {
					t.Fatalf("delivery must not stop the upstream read: %v", err)
				}
				if tc.bufferFirst && i == 0 && running != 0 {
					t.Fatal("filtered frame entered processing")
				}
			}
			if !relay.responseSeen || calls != tc.wantCalls || running != tc.wantRunning {
				t.Fatalf("responseSeen=%t calls=%d running=%d", relay.responseSeen, calls, running)
			}
		})
	}
}
