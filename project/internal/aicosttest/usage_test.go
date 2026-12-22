package aicosttest

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

func ledgerPage(items string, more bool, cursor int64, currency string, unit int) string {
	return fmt.Sprintf(`{"success":true,"data":{"items":%s,"has_more":%t,"next_before_id":%d,"start_timestamp":0,"end_timestamp":0,"currency":%q,"quota_per_unit":%d}}`, items, more, cursor, currency, unit)
}

func ledgerItem(id int, kind, requestID, model string, quota int, amount string) string {
	return fmt.Sprintf(`{"id":%d,"type":%q,"request_id":%q,"model":%q,"quota":%d,"amount":%s}`, id, kind, requestID, model, quota, amount)
}

func testUsageClient(t *testing.T, handler http.HandlerFunc) *Client {
	t.Helper()
	server := httptest.NewServer(handler)
	t.Cleanup(server.Close)
	// The trusted origin and transport are injected only inside this package's
	// tests; production callers cannot supply an arbitrary destination.
	return &Client{origin: server.URL, token: "test-secret", usage: &usageLimiter{interval: time.Nanosecond}, http: &http.Client{
		Transport:     server.Client().Transport,
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
	}}
}

func TestReconcileUsageRefundAcrossPages(t *testing.T) {
	first := ledgerItem(42, "consume", "req_123", "model-one", 25, "0.05")
	refund := ledgerItem(41, "refund", "req_123", "model-one", 5, "0.01")
	calls := 0
	client := testUsageClient(t, func(w http.ResponseWriter, r *http.Request) {
		calls++
		if r.Method != http.MethodGet || r.URL.Path != "/api/usage/token/logs" || r.URL.Query().Get("request_id") != "req_123" ||
			r.Header.Get("Authorization") != "Bearer test-secret" || r.URL.Query().Has("model") {
			t.Errorf("unexpected ledger request")
		}
		switch calls {
		case 1:
			if r.URL.Query().Has("before_id") {
				t.Error("unexpected first cursor")
			}
			fmt.Fprint(w, ledgerPage("["+first+"]", true, 42, "USD", 500))
		case 2:
			if r.URL.Query().Get("before_id") != "42" {
				t.Error("missing next cursor")
			}
			fmt.Fprint(w, ledgerPage("["+refund+"]", false, 0, "USD", 500))
		default:
			t.Error("unexpected extra request")
		}
	})
	got, err := client.ReconcileUsage(context.Background(), "req_123", "model-one")
	if err != nil || got.USD == nil || got.USD.RatString() != "1/25" || got.LogCount != 2 || calls != 2 {
		t.Fatalf("unexpected reconciliation: %+v, %v, calls=%d", got, err, calls)
	}
}

func TestReconcileUsageAssociatedTaskID(t *testing.T) {
	for _, tt := range []struct{ name, consumeTask, refundTask, want string }{
		{"same task on both pages", `"task_123"`, `"task_123"`, "task_123"},
		{"optional on consume", "", `"task_123"`, "task_123"},
		{"optional on refund", `"task_123"`, "", "task_123"},
		{"no association", "", "", ""},
		{"request is not a task", `"req_123"`, "", ""},
		{"contradiction across pages", `"task_123"`, `"task_456"`, ""},
		{"malformed association", `"task_123"`, `"../other"`, ""},
		{"wrong JSON type", `42`, `"task_123"`, ""},
	} {
		t.Run(tt.name, func(t *testing.T) {
			withTask := func(item, task string) string {
				if task != "" {
					return strings.TrimSuffix(item, "}") + `,"task_id":` + task + "}"
				}
				return item
			}
			first := withTask(ledgerItem(42, "consume", "req_123", "model-one", 25, "0.05"), tt.consumeTask)
			second := withTask(ledgerItem(41, "refund", "req_123", "model-one", 5, "0.01"), tt.refundTask)
			client := testUsageClient(t, func(w http.ResponseWriter, r *http.Request) {
				if r.URL.Query().Get("before_id") == "42" {
					fmt.Fprint(w, ledgerPage("["+second+"]", false, 0, "CNY", 500))
					return
				}
				fmt.Fprint(w, ledgerPage("["+first+"]", true, 42, "CNY", 500))
			})
			got, err := client.ReconcileUsage(t.Context(), "req_123", "model-one")
			if err != nil || got.AssociatedTaskID("req_123") != tt.want || got.USD == nil || got.USD.RatString() != "1/25" {
				t.Fatalf("association or independent amount incorrect: %+v, %v", got, err)
			}
		})
	}
}

func TestReconcileUsageRejectsTaskAssociationFromWrongModel(t *testing.T) {
	row := strings.TrimSuffix(ledgerItem(42, "consume", "req_123", "model-other", 25, "0.05"), "}") + `,"task_id":"task_123"}`
	client := testUsageClient(t, func(w http.ResponseWriter, _ *http.Request) {
		fmt.Fprint(w, ledgerPage("["+row+"]", false, 0, "CNY", 500))
	})
	got, err := client.ReconcileUsage(t.Context(), "req_123", "model-one")
	if !errors.Is(err, ErrUsageConflict) || got.AssociatedTaskID("req_123") != "" {
		t.Fatalf("wrong model returned recovery evidence: %+v, %v", got, err)
	}
}

func TestReconcileUsageRejectsReplayAcrossCursor(t *testing.T) {
	first := ledgerItem(42, "consume", "req_123", "model-one", 25, "0.05")
	calls := 0
	client := testUsageClient(t, func(w http.ResponseWriter, _ *http.Request) {
		calls++
		if calls == 1 {
			fmt.Fprint(w, ledgerPage("["+first+"]", true, 41, "USD", 500))
			return
		}
		fmt.Fprint(w, ledgerPage("["+first+"]", false, 0, "USD", 500))
	})
	if _, err := client.ReconcileUsage(context.Background(), "req_123", "model-one"); !errors.Is(err, ErrUnreconciled) {
		t.Fatalf("replayed higher log ID across cursor accepted: %v", err)
	}
}

func TestReconcileUsageRejectsSkippedCursor(t *testing.T) {
	calls := 0
	client := testUsageClient(t, func(w http.ResponseWriter, _ *http.Request) {
		calls++
		fmt.Fprint(w, ledgerPage("["+ledgerItem(42, "consume", "req_123", "model-one", 25, "0.05")+"]", true, 40, "USD", 500))
	})
	if _, err := client.ReconcileUsage(context.Background(), "req_123", "model-one"); !errors.Is(err, ErrUnreconciled) || calls != 1 {
		t.Fatalf("skipped ledger row accepted: %v (calls=%d)", err, calls)
	}
}

func TestReconcileUsageTerminalCursorIsNotAnotherPage(t *testing.T) {
	client := testUsageClient(t, func(w http.ResponseWriter, _ *http.Request) {
		fmt.Fprint(w, ledgerPage("["+ledgerItem(42, "consume", "req_123", "model-one", 25, "0.05")+"]", false, 41, "USD", 500))
	})
	result, err := client.ReconcileUsage(context.Background(), "req_123", "model-one")
	if err != nil || result.USD == nil || result.USD.RatString() != "1/20" {
		t.Fatalf("terminal page with unused cursor rejected: %+v %v", result, err)
	}
}

func TestReconcileUsageRejectsUncertainLedger(t *testing.T) {
	good := ledgerItem(12, "consume", "req_123", "model-one", 25, "0.05")
	tests := []struct{ name, body string }{
		{"empty", ledgerPage("[]", false, 0, "USD", 500)},
		{"currency", ledgerPage("["+good+"]", false, 0, "EUR", 500)},
		{"unit", ledgerPage("["+good+"]", false, 0, "USD", 0)},
		{"wrong amount", ledgerPage("["+ledgerItem(12, "consume", "req_123", "model-one", 25, "0.0501")+"]", false, 0, "USD", 500)},
		{"invalid amount", strings.Replace(ledgerPage("["+good+"]", false, 0, "USD", 500), `"amount":0.05`, `"amount":"0.05"`, 1)},
		{"wrong request", ledgerPage("["+ledgerItem(12, "consume", "other_req", "model-one", 25, "0.05")+"]", false, 0, "USD", 500)},
		{"wrong model", ledgerPage("["+ledgerItem(12, "consume", "req_123", "other-model", 25, "0.05")+"]", false, 0, "USD", 500)},
		{"unknown type", ledgerPage("["+ledgerItem(12, "credit", "req_123", "model-one", 25, "0.05")+"]", false, 0, "USD", 500)},
		{"negative net", ledgerPage("["+ledgerItem(12, "refund", "req_123", "model-one", 25, "0.05")+"]", false, 0, "USD", 500)},
		{"missing fields", `{"success":true,"data":{"items":[{}],"currency":"USD"}}`},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			client := testUsageClient(t, func(w http.ResponseWriter, _ *http.Request) { fmt.Fprint(w, tc.body) })
			got, err := client.ReconcileUsage(context.Background(), "req_123", "model-one")
			if !errors.Is(err, ErrUnreconciled) || got.USD != nil {
				t.Fatalf("expected unreconciled, got %+v, %v", got, err)
			}
			if tc.name == "empty" && errors.Is(err, ErrUsageConflict) {
				t.Fatal("a ledger awaiting publication is not contradictory")
			}
			if (tc.name == "wrong amount" || tc.name == "wrong request" || tc.name == "wrong model") && !errors.Is(err, ErrUsageConflict) {
				t.Fatalf("expected a distinct conflict for %s", tc.name)
			}
		})
	}
}

func TestReconcileUsageAcceptsRMBAndLegacyLabelWithoutConversion(t *testing.T) {
	for _, currency := range []string{"USD", "CNY"} {
		t.Run(currency, func(t *testing.T) {
			client := testUsageClient(t, func(w http.ResponseWriter, _ *http.Request) {
				items := ledgerItem(42, "refund", "req_123", "model-one", 5, "0.01") + "," + ledgerItem(41, "consume", "req_123", "model-one", 25, "0.05")
				fmt.Fprint(w, ledgerPage("["+items+"]", false, 0, currency, 500))
			})
			result, err := client.ReconcileUsage(t.Context(), "req_123", "model-one")
			if err != nil || result.USD == nil || result.USD.RatString() != "1/25" {
				t.Fatalf("label %s must preserve exact net amount: %+v, %v", currency, result, err)
			}
		})
	}
}

func TestReconcileUsageInvalidInputNeverRequests(t *testing.T) {
	client := testUsageClient(t, func(http.ResponseWriter, *http.Request) { t.Error("unexpected network request") })
	for _, id := range []string{"", "../../secret", "id?token=secret", " id", strings.Repeat("x", 129)} {
		if _, err := client.ReconcileUsage(context.Background(), id, "model-one"); !errors.Is(err, ErrInput) {
			t.Errorf("id %q: %v", id, err)
		}
	}
}

func TestReconcileUsagePaginationLoopAndPageLimit(t *testing.T) {
	for _, tc := range []struct {
		name string
		next func(int) int64
	}{
		{"loop", func(int) int64 { return 10 }},
		{"limit", func(i int) int64 { return int64(100 - i) }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			calls := 0
			client := testUsageClient(t, func(w http.ResponseWriter, _ *http.Request) {
				calls++
				fmt.Fprint(w, ledgerPage("["+ledgerItem(calls, "consume", "req_123", "model-one", 5, "0.01")+"]", true, tc.next(calls), "USD", 500))
			})
			_, err := client.ReconcileUsage(context.Background(), "req_123", "model-one")
			if !errors.Is(err, ErrUnreconciled) || calls > maxUsagePages {
				t.Fatalf("err=%v calls=%d", err, calls)
			}
		})
	}
}

func TestReconcileUsageRejectsChangedUnitAndOversizedBody(t *testing.T) {
	for _, oversized := range []bool{false, true} {
		calls := 0
		client := testUsageClient(t, func(w http.ResponseWriter, _ *http.Request) {
			calls++
			if oversized {
				fmt.Fprint(w, strings.Repeat("x", maxJSONBytes+1))
				return
			}
			unit := 500
			if calls == 2 {
				unit = 1000
			}
			fmt.Fprint(w, ledgerPage("["+ledgerItem(calls, "consume", "req_123", "model-one", 5, "0.01")+"]", calls == 1, 10*int64(2-calls), "USD", unit))
		})
		_, err := client.ReconcileUsage(context.Background(), "req_123", "model-one")
		if oversized && !errors.Is(err, ErrResponse) || !oversized && !errors.Is(err, ErrUnreconciled) {
			t.Errorf("oversized=%t, err=%v", oversized, err)
		}
	}
}

func TestReconcileUsageRedactsErrorsAndRejectsRedirect(t *testing.T) {
	client := testUsageClient(t, func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Query().Get("before_id") != "" {
			t.Error("unexpected cursor")
		}
		w.Header().Set("Location", "https://evil.example/steal?token=test-secret")
		w.WriteHeader(http.StatusFound)
		fmt.Fprint(w, `{"message":"test-secret req_123 private-user"}`)
	})
	_, err := client.ReconcileUsage(context.Background(), "req_123", "model-one")
	if !errors.Is(err, ErrStatus) || strings.Contains(err.Error(), "test-secret") || strings.Contains(err.Error(), "req_123") || strings.Contains(err.Error(), "private-user") {
		t.Fatalf("unsafe error: %v", err)
	}
}
