package main

import (
	"context"
	"errors"
	"testing"
	"time"

	"ai-drama-studio-server/internal/models"
)

func TestDrainAsyncDispatchHonorsWorkerAndDeadline(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	done := make(chan struct{})
	result := make(chan error, 1)
	go func() { result <- drainAsyncDispatch(ctx, done) }()
	select {
	case err := <-result:
		t.Fatalf("shutdown did not wait for dispatcher: %v", err)
	default:
	}
	close(done)
	if err := <-result; err != nil {
		t.Fatal(err)
	}
	cancel()
	if err := drainAsyncDispatch(ctx, make(chan struct{})); !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}
	if err := drainAsyncDispatch(ctx, nil); err != nil {
		t.Fatal(err)
	}
}

func TestAsyncTextIsOffWithoutConfig(t *testing.T) {
	opts, read, err := loadAsyncText(t.Context(), nil, models.PublicStore{}, func(string) string { return "" })
	if err != nil || read || opts != nil {
		t.Fatalf("default startup must not require new schema: %v %v %v", opts, read, err)
	}
	if _, _, err := loadAsyncText(t.Context(), nil, models.PublicStore{}, func(name string) string {
		if name == "APP_ASYNC_TEXT_ACCEPT" {
			return "1"
		}
		return ""
	}); err == nil {
		t.Fatal("acceptance cannot start while dispatch is off")
	}
}

func TestSharedTextQuotaBindsCredentialsWithoutPerModelBuckets(t *testing.T) {
	lookup, err := parseSharedTextQuota(`{"primary-token":{"scope":"codex","per_minute":180},"channel:aux":{"scope":"codex","per_minute":180}}`)
	if err != nil {
		t.Fatal(err)
	}
	scope, spacing := lookup("primary-token", "model-one")
	other, otherSpacing := lookup("channel:aux", "model-two")
	if scope != "codex" || scope != other || spacing != otherSpacing || spacing != 333333334*time.Nanosecond {
		t.Fatalf("%s %s %v %v", scope, other, spacing, otherSpacing)
	}
	if scope, _ := lookup("unconfigured", "model-one"); scope != "" {
		t.Fatal("unconfigured scope borrowed quota")
	}
	if _, err := parseSharedTextQuota(`{"a":{"scope":"same","per_minute":180},"b":{"scope":"same","per_minute":200}}`); err == nil {
		t.Fatal("conflicting limits")
	}
}

func TestSharedTextQuotaSupportsTwoHundredRequestsPerSecond(t *testing.T) {
	lookup, err := parseSharedTextQuota(`{"primary-token":{"scope":"fixture","per_minute":12000}}`)
	if err != nil {
		t.Fatal(err)
	}
	if scope, spacing := lookup("primary-token", "gpt-6-luna"); scope != "fixture" || spacing != 5*time.Millisecond {
		t.Fatalf("scope=%q spacing=%v", scope, spacing)
	}
	if _, err := parseSharedTextQuota(`{"primary-token":{"scope":"fixture","per_minute":12001}}`); err == nil {
		t.Fatal("accepted rate above 200 requests/second")
	}
}

func TestAsyncTextDispatchTuningIsExplicitAndBounded(t *testing.T) {
	for _, tc := range []struct {
		rawInterval, rawWorkers string
		interval                time.Duration
		workers                 int
	}{
		{"", "", 100 * time.Millisecond, 8},
		{"5ms", "64", 5 * time.Millisecond, 64},
		{"1ms", "64", 0, 0},
		{"5ms", "512", 0, 0},
		{"automatic", "64", 0, 0},
	} {
		getenv := map[string]string{"APP_ASYNC_TEXT_DISPATCH_INTERVAL": tc.rawInterval, "APP_ASYNC_TEXT_DISPATCH_WORKERS": tc.rawWorkers}
		interval, workers, err := asyncDispatchTuning(func(key string) string { return getenv[key] })
		if (err != nil) != (tc.workers == 0) || interval != tc.interval || workers != tc.workers {
			t.Fatalf("%q/%q: got %s/%d/%v", tc.rawInterval, tc.rawWorkers, interval, workers, err)
		}
	}
}

func TestSharedTextQuotaRejectsAmbiguousConfiguration(t *testing.T) {
	for _, raw := range []string{
		`{"a":{"scope":"x","per_minute":180},"\u0061":{"scope":"y","per_minute":180}}`,
		`{"a":{"scope":"x","scope":"y","per_minute":180}}`,
		`{"a":{"scope":"x","per_minute":180,"per_minut":9000}}`,
		`{"a":{"Scope":"x","per_minute":180}}`,
		`{"a":{"scope":"x","per_second":200,"per_second":100}}`,
		`{"a":{"scope":"x","per_second":200,"per_minute":0}}`,
		`{"a":{"scope":"x","Per_Second":200}}`,
		`{"a":{"scope":"x","per_second":null}}`,
		`{"a":{"scope":"x","per_second":0}}`,
		`{"a":{"scope":"x","per_second":1001}}`,
		`{"a":{"scope":"x","per_second":200},"b":{"scope":"x","per_minute":11999}}`,
		`{"a":{"scope":"x","per_minute":180}} {}`,
		`{" a":{"scope":"x","per_minute":180}}`,
	} {
		if _, err := parseSharedTextQuota(raw); err == nil {
			t.Fatalf("ambiguous configuration accepted: %s", raw)
		}
	}
}

func TestSharedTextQuotaSupportsProviderPerSecondLimits(t *testing.T) {
	lookup, err := parseSharedTextQuota(`{"primary-token":{"scope":"aicost-text","per_second":200},"channel:aux":{"scope":"aicost-text","per_second":200},"channel:rpm":{"scope":"aicost-text","per_minute":12000},"channel:fast":{"scope":"fast","per_second":1000}}`)
	if err != nil {
		t.Fatal(err)
	}
	for _, credential := range []string{"primary-token", "channel:aux", "channel:rpm"} {
		if scope, spacing := lookup(credential, "any-model"); scope != "aicost-text" || spacing != 5*time.Millisecond {
			t.Fatalf("got %s, %v", scope, spacing)
		}
	}
	if scope, spacing := lookup("channel:fast", "any-model"); scope != "fast" || spacing != time.Millisecond {
		t.Fatalf("got %s, %v", scope, spacing)
	}
	for _, invalid := range []string{
		`{"a":{"scope":"same","per_minute":180,"per_second":3}}`,
		`{"a":{"scope":"same","per_second":200},"b":{"scope":"same","per_second":180}}`,
	} {
		if _, err := parseSharedTextQuota(invalid); err == nil {
			t.Fatal("accepted ambiguous or conflicting limits")
		}
	}
}
