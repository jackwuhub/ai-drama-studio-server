package main

import (
	"bytes"
	"context"
	"errors"
	"math/big"
	"strings"
	"testing"
	"time"

	"ai-drama-studio-server/internal/aicosttest"
)

type fakeUsageClient struct {
	calls     int
	id, model string
	result    aicosttest.UsageSummary
	err       error
}

func (f *fakeUsageClient) ReconcileUsage(ctx context.Context, id, model string) (aicosttest.UsageSummary, error) {
	f.calls++
	f.id, f.model = id, model
	deadline, ok := ctx.Deadline()
	if !ok || time.Until(deadline) > 30*time.Second || time.Until(deadline) < 25*time.Second {
		panic("expected approximately 30-second deadline")
	}
	return f.result, f.err
}

func fakeEnv(values map[string]string) func(string) string {
	return func(key string) string { return values[key] }
}

func TestDefaultAndMissingInputsNeverCreateClient(t *testing.T) {
	for _, values := range []map[string]string{
		nil,
		{"AICOST_USAGE_CHECK_RUN": "true", "AICOST_REQUEST_ID": "secret-id", "AICOST_TEST_MODEL": "secret-model", "AICOST_TOKEN": "secret-token"},
		{"AICOST_USAGE_CHECK_RUN": "1"},
		{"AICOST_USAGE_CHECK_RUN": "1", "AICOST_REQUEST_ID": "secret-id", "AICOST_TEST_MODEL": "secret-model"},
	} {
		created := 0
		var output bytes.Buffer
		err := run(context.Background(), fakeEnv(values), func(string) (usageClient, error) {
			created++
			return nil, errors.New("unexpected")
		}, &output)
		if !errors.Is(err, errDisabled) || created != 0 || output.Len() != 0 {
			t.Fatalf("disabled invocation: created=%d output=%q err=%v", created, output.String(), err)
		}
	}
}

func TestSuccessOneCallAndExactAmounts(t *testing.T) {
	for _, tc := range []struct{ amount, want string }{
		{"7/1000", "0.007000"},
		{"1/3", "1/3"},
		{"1/10000000", "1/10000000"},
	} {
		t.Run(tc.amount, func(t *testing.T) {
			fake := &fakeUsageClient{result: aicosttest.UsageSummary{USD: mustRat(t, tc.amount), LogCount: 2}}
			created := 0
			var output bytes.Buffer
			err := run(context.Background(), fakeEnv(map[string]string{"AICOST_USAGE_CHECK_RUN": "1", "AICOST_REQUEST_ID": "secret-id", "AICOST_TEST_MODEL": "secret-model", "AICOST_TOKEN": "secret-token"}), func(token string) (usageClient, error) {
				created++
				if token != "secret-token" {
					t.Error("wrong token")
				}
				return fake, nil
			}, &output)
			if err != nil || created != 1 || fake.calls != 1 || fake.id != "secret-id" || fake.model != "secret-model" || output.String() != "aicost-usage-check usd="+tc.want+" logs=2\n" {
				t.Fatalf("created=%d calls=%d output=%q err=%v", created, fake.calls, output.String(), err)
			}
			assertRedacted(t, output.String())
		})
	}
}

func TestCompareExactUSD(t *testing.T) {
	for _, tc := range []struct{ expected, want string }{
		{"0.0000001", "delta_usd=0 match=true"},
		{"0.0000002", "delta_usd=1/10000000 match=false"},
		{"0", "delta_usd=-1/10000000 match=false"},
	} {
		t.Run(tc.expected, func(t *testing.T) {
			var output bytes.Buffer
			fake := &fakeUsageClient{result: aicosttest.UsageSummary{USD: mustRat(t, "1/10000000"), LogCount: 1}}
			env := fakeEnv(map[string]string{
				"AICOST_USAGE_CHECK_RUN": "1", "AICOST_REQUEST_ID": "secret-id", "AICOST_TEST_MODEL": "secret-model",
				"AICOST_TOKEN": "secret-token", "AICOST_EXPECTED_USD": tc.expected,
			})
			err := run(context.Background(), env, func(string) (usageClient, error) { return fake, nil }, &output)
			if err != nil || !strings.HasSuffix(output.String(), tc.want+"\n") {
				t.Fatalf("output=%q err=%v", output.String(), err)
			}
			assertRedacted(t, output.String())
		})
	}
}

func TestFailuresRedactInputsAndUnderlyingErrors(t *testing.T) {
	values := map[string]string{"AICOST_USAGE_CHECK_RUN": "1", "AICOST_REQUEST_ID": "secret-id", "AICOST_TEST_MODEL": "secret-model", "AICOST_TOKEN": "secret-token"}
	for _, tc := range []struct {
		name       string
		factoryErr error
		result     aicosttest.UsageSummary
		callErr    error
	}{
		{"factory", errors.New("secret-token https://example.test/private"), aicosttest.UsageSummary{}, nil},
		{"request", nil, aicosttest.UsageSummary{}, errors.New("secret-id secret-model secret-token https://example.test/private")},
		{"bad summary", nil, aicosttest.UsageSummary{USD: mustRat(t, "-1"), LogCount: 2}, nil},
	} {
		t.Run(tc.name, func(t *testing.T) {
			fake := &fakeUsageClient{result: tc.result, err: tc.callErr}
			var output bytes.Buffer
			err := run(context.Background(), fakeEnv(values), func(string) (usageClient, error) { return fake, tc.factoryErr }, &output)
			if !errors.Is(err, errCheck) || output.Len() != 0 {
				t.Fatalf("err=%v output=%q", err, output.String())
			}
			if tc.factoryErr == nil && fake.calls != 1 || tc.factoryErr != nil && fake.calls != 0 {
				t.Fatalf("calls=%d", fake.calls)
			}
			assertRedacted(t, err.Error())
		})
	}
}

func mustRat(t *testing.T, text string) *big.Rat {
	t.Helper()
	r, ok := new(big.Rat).SetString(text)
	if !ok {
		t.Fatal("invalid test rational")
	}
	return r
}

func assertRedacted(t *testing.T, text string) {
	t.Helper()
	for _, secret := range []string{"secret-id", "secret-model", "secret-token", "https://"} {
		if strings.Contains(text, secret) {
			t.Fatalf("sensitive value in output: %q", text)
		}
	}
}
