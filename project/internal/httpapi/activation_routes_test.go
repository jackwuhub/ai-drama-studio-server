package httpapi

import (
	"fmt"
	"testing"
	"time"
)

func TestActivationRedeemLimiterPerAccountAndSource(t *testing.T) {
	start := time.Now()
	limiter := &activationRedeemLimiter{hits: make(map[string]redeemAttempts)}
	for i := 0; i < 5; i++ {
		if !limiter.allow(start, "user", fmt.Sprint(i)) {
			t.Fatal("unexpected early account limit")
		}
	}
	if limiter.allow(start, "user", "another source") {
		t.Fatal("new source bypassed account limit")
	}
	for i := 0; i < 30; i++ {
		if !limiter.allow(start, fmt.Sprint(i), "source") {
			t.Fatal("unexpected early source limit")
		}
	}
	if limiter.allow(start, "another user", "source") {
		t.Fatal("new account bypassed source limit")
	}
	if !limiter.allow(start.Add(time.Minute), "user", "source") {
		t.Fatal("limit never expires")
	}
}
