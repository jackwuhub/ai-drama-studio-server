package xiaoxiao

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strconv"
	"strings"
	"testing"
	"time"
)

const billingLogFixture = `{"id":42,"request_id":"req_1","model_name":"Exact-Model","type":2,"quota":9007199254740993,"prompt_tokens":0,"completion_tokens":7,"content":"secret-content","other":%s}`
const billingDetailFixture = `{"matched_tier":"standard","billing_unit":"token","billing_source":"wallet","cache_tokens":0,"expr":"never evaluate","sensitive":"secret-content"}`
const billingTaskFixture = `{"task_id":"task_1","status":"SUCCESS","quota":0,"data":"secret-content"}`

func billingPage(page, size, total int, items ...string) string {
	return fmt.Sprintf(`{"success":true,"data":{"page":%d,"page_size":%d,"total":%d,"items":[%s]}}`, page, size, total, strings.Join(items, ","))
}

func billingPanelFixture(t *testing.T, transport func(*http.Request) (*http.Response, error)) *PanelClient {
	t.Helper()
	c, err := NewPanelClient("fixture-billing-token", func(http.RoundTripper) http.RoundTripper {
		return roundTripFunc(func(req *http.Request) (*http.Response, error) {
			if req.Method != http.MethodGet || req.URL.Scheme+"://"+req.URL.Host != PanelOrigin || req.Body != nil || req.Header.Get("Cookie") != "" {
				t.Fatal("unexpected outbound panel request")
			}
			auth := "Bearer fixture-billing-token"
			if req.URL.Path == "/api/status" {
				auth = ""
			}
			if req.Header.Get("Authorization") != auth {
				t.Fatal("panel auth sent to wrong endpoint or missing")
			}
			return transport(req)
		})
	})
	if err != nil {
		t.Fatal(err)
	}
	return c
}

func TestVerifyBillingAccessRequiresPrivateEndpoint(t *testing.T) {
	for _, tc := range []struct {
		status int
		body   string
		ok     bool
	}{
		{200, billingPage(1, 1, 0), true},
		{401, `{}`, false},
		{200, `{"success":false}`, false},
	} {
		panel := billingPanelFixture(t, func(req *http.Request) (*http.Response, error) {
			if req.URL.Path != "/api/log/self" || req.URL.RawQuery != "p=1&page_size=1" {
				t.Fatalf("unexpected readiness request: %s", req.URL)
			}
			return fixtureResponse(tc.status, tc.body), nil
		})
		if err := panel.VerifyBillingAccess(t.Context()); (err == nil) != tc.ok {
			t.Fatalf("status %d: got %v", tc.status, err)
		}
	}
}

func TestBillingEvidenceRejectsAmbiguousJSONFields(t *testing.T) {
	row := fmt.Sprintf(billingLogFixture, billingDetailFixture)
	for _, ambiguous := range []string{
		strings.Replace(row, `"quota":`, `"QUOTA":17,"quota":`, 1),
		strings.Replace(row, `"matched_tier":`, `"MATCHED_TIER":"long_context","matched_tier":`, 1),
		strings.Replace(row, `"request_id":"req_1"`, `"request_id":"req_1","REQUEST_ID":"different"`, 1),
	} {
		panel := billingPanelFixture(t, func(*http.Request) (*http.Response, error) {
			return fixtureResponse(200, billingPage(1, 1, 1, ambiguous)), nil
		})
		if _, err := panel.BillingEvidence(t.Context(), "req_1", "Exact-Model", ""); !errors.Is(err, ErrResponse) {
			t.Fatalf("ambiguous bill accepted, error = %v", err)
		}
	}
}

func TestBillingEvidenceExactLogAndSafeProjection(t *testing.T) {
	for _, detail := range []string{billingDetailFixture, strconv.Quote(billingDetailFixture)} {
		calls := 0
		logRow := fmt.Sprintf(billingLogFixture, detail)
		c := billingPanelFixture(t, func(req *http.Request) (*http.Response, error) {
			calls++
			if req.URL.Path != "/api/log/self" || req.URL.RawQuery != "p=1&page_size=100&request_id=req_1" {
				t.Fatalf("expected scoped log lookup, got %s", req.URL)
			}
			// A fuzzy server match or a server that ignores the filter cannot
			// supply evidence for the wrong request ID, even with matching model.
			return fixtureResponse(200, billingPage(1, 2, 2, strings.Replace(logRow, `"req_1"`, `"req_11"`, 1), logRow)), nil
		})
		got, err := c.BillingEvidence(t.Context(), "req_1", "Exact-Model", "task_1")
		if err != nil || got.Source != BillingEvidenceLog || got.RequestID != "req_1" || got.TaskID != "" || got.ModelName != "Exact-Model" ||
			got.LogID != 42 || got.LogType != 2 || got.Quota != 9007199254740993 || got.PromptTokens == nil || *got.PromptTokens != 0 ||
			got.CompletionTokens == nil || *got.CompletionTokens != 7 || got.MatchedTier != "standard" || got.BillingUnit != "token" ||
			got.BillingSource != "wallet" || got.CacheTokens == nil || *got.CacheTokens != 0 || calls != 1 {
			t.Fatalf("wrong exact evidence: %+v, %v (calls=%d)", got, err, calls)
		}
		encoded, _ := json.Marshal(got)
		if strings.Contains(string(encoded), "secret-content") || strings.Contains(string(encoded), "never evaluate") {
			t.Fatal("billing evidence disclosed raw metadata")
		}
	}
}

func TestBillingConsumptionMissingNeverReadsTaskQuota(t *testing.T) {
	calls := 0
	c := billingPanelFixture(t, func(req *http.Request) (*http.Response, error) {
		calls++
		if req.URL.Path != "/api/log/self" || req.URL.Query().Get("request_id") != "req_1" {
			t.Fatalf("unexpected non-consumption lookup: %s", req.URL)
		}
		return fixtureResponse(200, billingPage(1, 100, 0)), nil
	})
	if got, err := c.BillingConsumption(t.Context(), "req_1", "Exact-Model"); got != (BillingEvidence{}) ||
		!errors.Is(err, ErrBillingEvidenceNotFound) || calls != 1 {
		t.Fatalf("missing consumption must stay pending: %+v %v (calls=%d)", got, err, calls)
	}
}

func TestBillingConsumptionObservedStandardTokenRecord(t *testing.T) {
	// Reconstructed from a live read: identifiers and unrelated metadata are
	// synthetic; quota, token counts and the accepted field names are retained.
	const row = `{"id":7,"request_id":"fixture_standard_token","model_name":"gpt-6.2-sol","type":2,"quota":12,"prompt_tokens":15,"completion_tokens":26,"other":{"billing_source":"wallet","matched_tier":"standard","billing_unit":"token"}}`
	panel := billingPanelFixture(t, func(req *http.Request) (*http.Response, error) {
		if req.URL.Path != "/api/log/self" || req.URL.Query().Get("request_id") != "fixture_standard_token" {
			t.Fatalf("unexpected request: %s", req.URL)
		}
		return fixtureResponse(200, billingPage(1, 100, 1, row)), nil
	})
	evidence, err := panel.BillingConsumption(t.Context(), "fixture_standard_token", "gpt-6.2-sol")
	if err != nil || evidence.Source != BillingEvidenceLog || evidence.LogType != 2 || evidence.Quota != 12 ||
		evidence.PromptTokens == nil || *evidence.PromptTokens != 15 || evidence.CompletionTokens == nil || *evidence.CompletionTokens != 26 ||
		evidence.BillingSource != "wallet" || evidence.MatchedTier != "standard" || evidence.BillingUnit != "token" {
		t.Fatalf("unexpected statement projection: %+v, %v", evidence, err)
	}
}

func TestBillingConsumptionTieredTokenJSONString(t *testing.T) {
	// Preserve the observed wire shape without retaining request or account IDs.
	const row = `{"id":8,"request_id":"fixture_tiered","model_name":"gpt-6.2-sol","type":2,"quota":18,"prompt_tokens":11,"completion_tokens":42,"other":"{\"billing_mode\":\"tiered_expr\",\"billing_source\":\"wallet\",\"billing_unit\":\"token\",\"cache_tokens\":7,\"matched_tier\":\"standard\",\"expr_b64\":\"ignored\"}"}`
	panel := billingPanelFixture(t, func(*http.Request) (*http.Response, error) {
		return fixtureResponse(200, billingPage(1, 100, 1, row)), nil
	})
	e, err := panel.BillingConsumption(t.Context(), "fixture_tiered", "gpt-6.2-sol")
	if err != nil || e.Quota != 18 || e.BillingMode != "tiered_expr" || e.BillingUnit != "token" ||
		e.BillingSource != "wallet" || e.MatchedTier != "standard" || e.CacheTokens == nil || *e.CacheTokens != 7 ||
		e.PromptTokens == nil || *e.PromptTokens != 11 || e.CompletionTokens == nil || *e.CompletionTokens != 42 {
		t.Fatalf("unexpected tiered statement projection: %+v, %v", e, err)
	}
}

func TestBillingConsumptionVideoTaskUsage(t *testing.T) {
	const detail = `{"billing_mode":"tiered_expr","is_task":true,"matched_tier":"480p","task_id":"task_fixture","request_path":"/v1/videos","usage_facts":{"billable_seconds":4,"output_count":1,"resolution":"480p","seconds":4,"upstream_credits":6}}`
	row := fmt.Sprintf(`{"id":9,"request_id":"req_video","model_name":"h3-video","type":2,"quota":36986,"prompt_tokens":0,"completion_tokens":0,"other":%s}`, strconv.Quote(detail))
	panel := billingPanelFixture(t, func(*http.Request) (*http.Response, error) {
		return fixtureResponse(200, billingPage(1, 100, 1, row)), nil
	})
	e, err := panel.BillingConsumption(t.Context(), "req_video", "h3-video")
	if err != nil || !e.HasVideoTaskEvidence() || e.TaskID != "task_fixture" || e.Quota != 36986 ||
		e.MatchedTier != "480p" || e.VideoUsage.Resolution != "480p" || *e.VideoUsage.OutputCount != 1 ||
		*e.VideoUsage.BillableSeconds != 4 || *e.VideoUsage.Seconds != 4 || *e.VideoUsage.UpstreamCredits != 6 {
		t.Fatalf("unexpected video task projection: %+v, %v", e, err)
	}
}

func TestBillingEvidenceRejectsConflictsAndIncompleteLogsWithoutFallback(t *testing.T) {
	row := fmt.Sprintf(billingLogFixture, billingDetailFixture)
	for _, tc := range []struct {
		name     string
		response []string
		want     error
	}{
		{"refund", []string{billingPage(1, 1, 1, strings.Replace(row, `"type":2`, `"type":6`, 1))}, ErrBillingEvidenceAmbiguous},
		{"duplicate later page", []string{billingPage(1, 1, 2, row), billingPage(2, 1, 2, row)}, ErrBillingEvidenceAmbiguous},
		{"invalid tier", []string{billingPage(1, 1, 1, strings.Replace(row, `"standard"`, `"invalid tier"`, 1))}, ErrResponse},
		{"negative usage", []string{billingPage(1, 1, 1, strings.Replace(row, `"prompt_tokens":0`, `"prompt_tokens":-1`, 1))}, ErrResponse},
		{"missing quota", []string{billingPage(1, 1, 1, strings.Replace(row, `"quota":9007199254740993,`, "", 1))}, ErrResponse},
		{"short page", []string{billingPage(1, 2, 2, row)}, ErrResponse},
		{"unstable pagination", []string{billingPage(1, 1, 2, row), billingPage(2, 1, 3, row)}, ErrResponse},
		{"over scan limit", []string{billingPage(1, 1, billingPageLimit+1, row)}, ErrResponse},
		{"failed response", []string{`{"success":false,"message":"secret-content"}`}, ErrResponse},
	} {
		t.Run(tc.name, func(t *testing.T) {
			calls := 0
			c := billingPanelFixture(t, func(req *http.Request) (*http.Response, error) {
				calls++
				if req.URL.Path != "/api/log/self" || req.URL.Query().Get("p") != strconv.Itoa(calls) || calls > len(tc.response) {
					t.Fatal("unexpected panel call, or used fallback on invalid evidence")
				}
				return fixtureResponse(200, tc.response[calls-1]), nil
			})
			got, err := c.BillingEvidence(t.Context(), "req_1", "Exact-Model", "task_1")
			if got != (BillingEvidence{}) || !errors.Is(err, tc.want) || strings.Contains(err.Error(), "secret-content") || calls != len(tc.response) {
				t.Fatalf("unexpected invalid-evidence outcome: %+v %v (calls=%d)", got, err, calls)
			}
		})
	}
}

func TestBillingEvidenceTaskFallback(t *testing.T) {
	similar := strings.Replace(billingTaskFixture, "task_1", "task_11", 1)
	for _, tc := range []struct {
		name, request, task string
		rows                []string
		want                error
	}{
		{"missing request", "", "task_1", []string{similar, billingTaskFixture}, nil},
		{"clean log miss", "req_1", "task_1", []string{similar, billingTaskFixture}, nil},
		{"exact task absent", "req_1", "task_1", []string{similar}, ErrBillingEvidenceNotFound},
		{"no task", "req_1", "", nil, ErrBillingEvidenceNotFound},
		{"duplicate task", "", "task_1", []string{billingTaskFixture, billingTaskFixture}, ErrBillingEvidenceAmbiguous},
		{"unsuccessful task", "", "task_1", []string{strings.Replace(billingTaskFixture, "SUCCESS", "FAILED", 1)}, ErrResponse},
		{"absent quota", "", "task_1", []string{strings.Replace(billingTaskFixture, `"quota":0,`, "", 1)}, ErrResponse},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var calls []string
			c := billingPanelFixture(t, func(req *http.Request) (*http.Response, error) {
				calls = append(calls, req.URL.Path)
				switch req.URL.Path {
				case "/api/log/self":
					return fixtureResponse(200, billingPage(1, 100, 0)), nil
				case "/api/task/self":
					return fixtureResponse(200, billingPage(1, 100, len(tc.rows), tc.rows...)), nil
				default:
					t.Fatal("unexpected path")
					return nil, nil
				}
			})
			got, err := c.BillingEvidence(t.Context(), tc.request, "Exact-Model", tc.task)
			if !errors.Is(err, tc.want) {
				t.Fatalf("task fallback mismatch: %+v %v", got, err)
			}
			if err == nil && got != (BillingEvidence{Source: BillingEvidenceTask, TaskID: "task_1", TaskStatus: "SUCCESS", Quota: 0}) {
				t.Fatalf("unexpected fallback evidence: %+v", got)
			}
			var wantCalls []string
			if tc.request != "" {
				wantCalls = append(wantCalls, "/api/log/self")
			}
			if tc.task != "" {
				wantCalls = append(wantCalls, "/api/task/self")
			}
			if strings.Join(calls, ",") != strings.Join(wantCalls, ",") {
				t.Fatalf("wrong lookup order: %v", calls)
			}
		})
	}
}

func TestBillingEvidenceRejectsInvalidIdentifiersBeforeNetwork(t *testing.T) {
	c := billingPanelFixture(t, func(*http.Request) (*http.Response, error) {
		t.Fatal("invalid identifiers initiated a panel call")
		return nil, nil
	})
	for _, values := range [][3]string{{}, {"req_1", "", "task_1"}, {"req_1&request_id=req_11", "model", "task_1"}, {"", "", "task/1"}} {
		if _, err := c.BillingEvidence(t.Context(), values[0], values[1], values[2]); !errors.Is(err, ErrPanelQuery) {
			t.Fatalf("accepted invalid identifiers: %v", values)
		}
	}
}

func TestBillingStatusOnlyProjectsCurrentUnauthenticatedDisplayMetadata(t *testing.T) {
	const shape = `{"success":true,"data":{"quota_per_unit":500000,"quota_display_type":"CNY","display_in_currency":true,"usd_exchange_rate":1,"custom_currency_exchange_rate":1.0000,"user":"secret-content"}}`
	for _, tc := range []struct {
		body string
		want error
	}{
		{shape, nil},
		{strings.Replace(shape, `"display_in_currency":true,`, "", 1), ErrResponse},
		{strings.Replace(shape, `500000`, `0`, 1), ErrResponse},
		{strings.Replace(shape, `1.0000`, `0`, 1), ErrResponse},
		{strings.Replace(shape, `1.0000`, `"1"`, 1), ErrResponse},
		{strings.Replace(shape, `1.0000`, `1e99999999`, 1), ErrResponse},
	} {
		c := billingPanelFixture(t, func(req *http.Request) (*http.Response, error) {
			if req.URL.Path != "/api/status" || req.URL.RawQuery != "" {
				t.Fatal("unexpected status path or query")
			}
			return fixtureResponse(200, tc.body), nil
		})
		status, err := c.BillingStatus(t.Context())
		if !errors.Is(err, tc.want) {
			t.Fatalf("unexpected status error: %v", err)
		}
		if err == nil && status != (BillingStatus{500000, "CNY", true, "1", "1.0000"}) {
			t.Fatalf("wrong metadata projection: %+v", status)
		}
	}
}

func TestBillingLane429CooldownIsSharedButOperatorReadsAreIsolated(t *testing.T) {
	calls := 0
	c := billingPanelFixture(t, func(req *http.Request) (*http.Response, error) {
		calls++
		if req.URL.Path == "/api/user/self" {
			return fixtureResponse(200, `{"success":true,"data":{"quota":0,"used_quota":0,"request_count":0}}`), nil
		}
		resp := fixtureResponse(http.StatusTooManyRequests, "secret-content")
		resp.Header.Set("Retry-After", "123")
		return resp, nil
	})
	_, err := c.BillingEvidence(t.Context(), "req_1", "Exact-Model", "task_1")
	var limited *BillingRateLimitError
	if !errors.Is(err, ErrBillingRateLimit) || !errors.As(err, &limited) || limited.RetryAfter != 123*time.Second || calls != 1 {
		t.Fatalf("wrong upstream rate-limit result: %v, %d calls", err, calls)
	}
	if _, err := c.BillingStatus(t.Context()); !errors.As(err, &limited) || limited.RetryAfter < time.Minute || calls != 1 {
		t.Fatalf("status bypassed billing cooldown: %v, %d calls", err, calls)
	}
	if _, err := c.Account(t.Context()); err != nil || calls != 2 {
		t.Fatalf("legacy operator read did not remain independent: %v, %d calls", err, calls)
	}
}

func TestPanelBillingLaneCapacityAndRetryDelay(t *testing.T) {
	now := time.Date(2026, 12, 24, 0, 0, 0, 0, time.UTC)
	var lane panelBillingLane
	for range maxBillingConcurrent {
		if err := lane.acquire(now); err != nil {
			t.Fatal(err)
		}
	}
	if err := lane.acquire(now); !errors.Is(err, ErrBillingBusy) {
		t.Fatalf("capacity was not enforced: %v", err)
	}
	lane.release()
	if err := lane.acquire(now); err != nil {
		t.Fatal("released slot could not be reused", err)
	}
	lane.release()
	lane.observe429(now, now.Add(120*time.Second).Format(http.TimeFormat))
	lane.observe429(now, "5")
	var limited *BillingRateLimitError
	if err := lane.acquire(now.Add(30 * time.Second)); !errors.As(err, &limited) || limited.RetryAfter != 90*time.Second {
		t.Fatalf("shorter 429 reduced cooldown: %v", err)
	}
	if err := lane.acquire(now.Add(120 * time.Second)); err != nil {
		t.Fatal("expired cooldown not released", err)
	}
	if billingRetryAfter(now, "invalid") != defaultBillingDelay || billingRetryAfter(now, "18446744073709551615") != maxBillingDelay {
		t.Fatal("invalid or excessive Retry-After not safely bounded")
	}
}

func TestBillingCanceledContextDoesNotUseLaneOrTransport(t *testing.T) {
	c := billingPanelFixture(t, func(*http.Request) (*http.Response, error) {
		t.Fatal("canceled context initiated a panel call")
		return nil, nil
	})
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if _, err := c.BillingEvidence(ctx, "req_1", "Exact-Model", ""); !errors.Is(err, context.Canceled) {
		t.Fatalf("canceled context not preserved: %v", err)
	}
}

func TestBillingConsumptionForTaskRequiresExactWalletLog(t *testing.T) {
	detail := `{"task_id":"task_1","is_task":true,"billing_source":"wallet","billing_unit":"token"}`
	row := fmt.Sprintf(billingLogFixture, detail)
	for _, tc := range []struct {
		name, model, task string
		wantError         bool
	}{
		{"exact", "Exact-Model", "task_1", false},
		{"different billed model", "Other-Model", "task_1", false},
		{"wrong task", "Exact-Model", "task_other", true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			panel := billingPanelFixture(t, func(req *http.Request) (*http.Response, error) {
				if req.URL.Path != "/api/log/self" {
					t.Fatal("unexpected endpoint")
				}
				body := strings.Replace(row, "Exact-Model", tc.model, 1)
				return fixtureResponse(200, billingPage(1, 100, 1, body)), nil
			})
			evidence, err := panel.BillingConsumptionForTask(t.Context(), tc.task, "Exact-Model")
			if (err != nil) != tc.wantError || !tc.wantError && (evidence.RequestID != "req_1" || evidence.TaskID != "task_1" || evidence.Source != BillingEvidenceLog) {
				t.Fatalf("evidence=%+v err=%v", evidence, err)
			}
		})
	}
}

func TestBillingConsumptionAcceptsPerRequestWithoutBillableSeconds(t *testing.T) {
	detail := `{"billing_mode":"tiered_expr","matched_tier":"per_request","is_task":true,"task_id":"task_1","model_price":0,"group_ratio":1,"usage_facts":{"output_count":1,"resolution":"720p","seconds":15,"videos":1}}`
	row := fmt.Sprintf(billingLogFixture, detail)
	panel := billingPanelFixture(t, func(*http.Request) (*http.Response, error) {
		return fixtureResponse(200, billingPage(1, 100, 1, row)), nil
	})
	e, err := panel.BillingConsumption(t.Context(), "req_1", "original-model")
	if err != nil || e.MatchedTier != "per_request" || e.VideoUsage == nil || e.VideoUsage.BillableSeconds != nil ||
		e.VideoUsage.Videos == nil || *e.VideoUsage.Videos != 1 || e.Rates == nil || (*e.Rates)["group_ratio"] != "1" {
		t.Fatalf("billed per-request facts rejected: %+v %v", e, err)
	}
}
