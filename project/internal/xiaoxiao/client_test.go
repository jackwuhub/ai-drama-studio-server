package xiaoxiao

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"image"
	"image/png"
	"io"
	"net/http"
	"strings"
	"testing"
	"time"

	"ai-drama-studio-server/internal/media"
	"ai-drama-studio-server/internal/textstream"
	"ai-drama-studio-server/internal/upstream"
	"ai-drama-studio-server/internal/upstreammedia"
)

type roundTripFunc func(*http.Request) (*http.Response, error)

func (f roundTripFunc) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

func TestBillingRequestIDPrefersDedicatedHeaderOverTrace(t *testing.T) {
	var observed string
	ctx := upstream.WithLedgerRequestObserver(t.Context(), func(id string) { observed = id })
	h := make(http.Header)
	h.Set("X-Request-Id", "edge-trace-123")
	h.Set(upstream.LedgerRequestIDHeader, "billing-request-456")
	if got := capturePanelRequestID(ctx, h); got != "billing-request-456" || observed != got {
		t.Fatalf("got %q, observed %q", got, observed)
	}
	observed = ""
	h.Set("X-New-Api-Request-Id", "conflicting-billing-request")
	if got := capturePanelRequestID(ctx, h); got != "" || observed != "" {
		t.Fatalf("conflict accepted: %q, %q", got, observed)
	}
	h.Del(upstream.LedgerRequestIDHeader)
	h.Del("X-New-Api-Request-Id")
	strict := WithStatementIdentity(ctx)
	if got := capturePanelRequestID(strict, h); got != "" || responseID(strict, got, "body-response-id") != "" || observed != "" {
		t.Fatalf("trace or body accepted as statement identity: %q, %q", got, observed)
	}
	if got := capturePanelRequestID(ctx, h); got != "edge-trace-123" || observed != got {
		t.Fatalf("legacy trace was not preserved: %q, %q", got, observed)
	}
}

func TestStatementIdentitySelectsOnlyUnambiguousPanelNumber(t *testing.T) {
	const panel = "20261224021607965421750" + "12345678AbCdEfGh"
	const other = "20261224021607965421750" + "12345678AbCdEfGi"
	const trace = "1b9080e5782b85d2d09848369125ebe5"
	for _, tc := range []struct {
		name, dedicated, want string
		values                []string
	}{
		{"stream and video single header", "", panel, []string{panel}},
		{"chat and image duplicate headers", "", panel, []string{trace, panel}},
		{"merged proxy header", "", panel, []string{panel + ", " + trace}},
		{"repeated same ID", "", panel, []string{panel, panel}},
		{"trace alone", "", "", []string{trace}},
		{"invalid calendar date", "", "", []string{"20261324021607965421750" + "12345678AbCdEfGh"}},
		{"two plausible IDs", "", "", []string{panel, other}},
		{"malformed dedicated header", "bad value", "", []string{panel}},
		{"dedicated header wins", "dedicated", "dedicated", []string{panel}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var observed string
			ctx := WithStatementIdentity(upstream.WithLedgerRequestObserver(t.Context(), func(id string) { observed = id }))
			h := http.Header{"X-Request-Id": tc.values}
			if tc.dedicated != "" {
				h.Set(upstream.LedgerRequestIDHeader, tc.dedicated)
			}
			if got := capturePanelRequestID(ctx, h); got != tc.want || observed != tc.want {
				t.Fatalf("got %q, observed %q, want %q", got, observed, tc.want)
			}
		})
	}
}

func TestNonStreamingChatKeepsPanelIDWhenGatewayAlsoReturnsTrace(t *testing.T) {
	const panel = "20261224021607965421750" + "12345678AbCdEfGh"
	const other = "20261224021607965421750" + "12345678AbCdEfGi"
	const trace = "1b9080e5782b85d2d09848369125ebe5"
	for _, tc := range []struct {
		name    string
		headers []string
		want    string
	}{
		{"separate headers", []string{trace, panel}, panel},
		{"combined headers", []string{trace + ", " + panel}, panel},
		{"two panel IDs", []string{trace, panel, other}, ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			for _, strict := range []bool{false, true} {
				c := fixtureClient(t, nil, func(req *http.Request) (*http.Response, error) {
					assertAPIRequest(t, req, http.MethodPost, "/v1/chat/completions", "Bearer fixture-token")
					resp := fixtureResponse(http.StatusOK, `{"object":"chat.completion","model":"gpt-6-sol","id":"result-only","choices":[{"message":{"role":"assistant","content":"OK"},"finish_reason":"stop"}],"usage":{"prompt_tokens":8,"completion_tokens":2,"total_tokens":10}}`)
					resp.Header["X-Request-Id"] = tc.headers
					return resp, nil
				})
				var observed string
				ctx := upstream.WithLedgerRequestObserver(t.Context(), func(id string) { observed = id })
				if strict {
					ctx = WithStatementIdentity(ctx)
				}
				got, err := c.Native(ctx, []byte(`{"model":"gpt-6-sol","messages":[{"role":"user","content":"test"}],"stream":false}`), false, false, func([]byte) error { return nil })
				if err != nil || !got.Complete || got.RequestID != tc.want || observed != tc.want {
					t.Fatalf("strict=%t request=%q observed=%q complete=%t err=%v", strict, got.RequestID, observed, got.Complete, err)
				}
			}
		})
	}
}

func fixtureClient(t *testing.T, hosts []string, transport roundTripFunc) *Client {
	t.Helper()
	c, err := NewClientWithMediaHosts("fixture-token", hosts, func(http.RoundTripper) http.RoundTripper { return transport })
	if err != nil {
		t.Fatal(err)
	}
	return c
}

func fixtureResponse(status int, body string) *http.Response {
	return &http.Response{StatusCode: status, Body: io.NopCloser(strings.NewReader(body)), Header: make(http.Header), ContentLength: int64(len(body))}
}

func assertAPIRequest(t *testing.T, req *http.Request, method, path, bearer string) {
	t.Helper()
	wantAccept := "application/json"
	if path == "/v1/chat/completions" {
		wantAccept = "application/json, text/event-stream"
	}
	if req.Method != method || req.URL.String() != BaseURL+path || req.Header.Get("Authorization") != bearer || req.Header.Get("Accept") != wantAccept {
		t.Fatalf("incorrect API request: %s %s", req.Method, req.URL)
	}
	if method == http.MethodPost && (req.GetBody != nil || req.Header.Get("Idempotency-Key") != "" || req.Header.Get("Content-Type") != "application/json") {
		t.Fatal("POST must be non-replayable JSON")
	}
}

func TestCatalogIsPublicAndVisibilityAuthenticated(t *testing.T) {
	const catalog = `{"base_url":"https://xiaoxiao.lat","currency":"CNY","count":1,"data":[{"id":"h3-video","category":"video","endpoint":"/v1/videos","pricing_cny":"sample", "billing_mode":"tiered_expr"}]}`
	c := fixtureClient(t, nil, func(req *http.Request) (*http.Response, error) {
		if req.URL.Path == catalogPath {
			assertAPIRequest(t, req, http.MethodGet, catalogPath, "")
			return fixtureResponse(200, catalog), nil
		}
		assertAPIRequest(t, req, http.MethodGet, "/v1/models", "Bearer fixture-token")
		return fixtureResponse(200, `{"data":[{"id":"h3-video"}]}`), nil
	})
	b, err := c.FetchCatalog(t.Context())
	if err != nil || string(b) != catalog {
		t.Fatalf("cannot fetch raw catalog: %v", err)
	}
	ids, err := c.FetchModelIDs(t.Context())
	if err != nil || len(ids) != 1 || ids[0] != "h3-video" {
		t.Fatalf("bad visibility list: %v %v", ids, err)
	}
	for _, malformed := range []string{"null", `{"count":2,"data":[{"id":"x","endpoint":"/v1/videos"}]}`, `{"data":[{"id":"x","endpoint":"/v1/videos"},{"id":"x","endpoint":"/v1/videos"}]}`} {
		if _, err := ParseCatalog([]byte(malformed)); !errors.Is(err, ErrResponse) {
			t.Fatal("accepted malformed catalog", malformed)
		}
	}
}

const chatInput = `{"model":"glm-5.3-flash","messages":[{"role":"user","content":"fixture"}],"stream":false,"max_tokens":64}`
const chatOutput = `{"id":"chatcmpl-fixture","object":"chat.completion","choices":[{"index":0,"message":{"role":"assistant","content":"ok"},"finish_reason":"stop"}],"usage":{"prompt_tokens":5,"completion_tokens":2,"total_tokens":7}}`

func TestNativeChatUsesOriginalJSONAndVerifiedUsage(t *testing.T) {
	var calls int
	c := fixtureClient(t, nil, func(req *http.Request) (*http.Response, error) {
		calls++
		assertAPIRequest(t, req, http.MethodPost, "/v1/chat/completions", "Bearer fixture-token")
		body, err := io.ReadAll(req.Body)
		if err != nil || string(body) != chatInput {
			t.Fatalf("unexpected request body: %v", err)
		}
		r := fixtureResponse(200, chatOutput)
		r.Header.Set("X-Request-Id", "fixture-request")
		return r, nil
	})
	var observed string
	ctx := upstream.WithLedgerRequestObserver(t.Context(), func(id string) { observed = id })
	emit := func(payload []byte) error {
		if string(payload) != chatOutput {
			t.Fatal("native JSON was modified")
		}
		return nil
	}
	result, err := c.Native(ctx, []byte(chatInput), false, false, emit)
	if err != nil || !result.Complete || result.Frames != 1 || result.Usage == nil || result.Usage.TotalTokens != 7 || result.RequestID != "fixture-request" || observed != result.RequestID {
		t.Fatalf("unexpected native result: %+v %v", result, err)
	}
	unsupported := strings.TrimSuffix(chatInput, "}") + `,"api_key":"caller"}`
	if _, err := c.Native(ctx, []byte(unsupported), false, true, emit); !errors.Is(err, textstream.ErrRequest) || calls != 1 {
		t.Fatal("unsupported stream contacted upstream")
	}
}

func TestGenericChatBindsExactModelAndRejectsUnverifiedResponses(t *testing.T) {
	const model = "exact-provider-model"
	body := strings.Replace(chatInput, "glm-5.3-flash", model, 1)
	base := strings.Replace(chatOutput, `"object":`, `"model":"`+model+`","object":`, 1)
	for _, tc := range []struct {
		name, output  string
		deliver, bill bool
	}{
		{"valid", base, true, true},
		{"explicit prompt and completion only", strings.Replace(base, `,"total_tokens":7`, "", 1), true, true},
		{"unverified usage", strings.Replace(base, `"total_tokens":7`, `"total_tokens":9`, 1), true, false},
		{"null total", strings.Replace(base, `"total_tokens":7`, `"total_tokens":null`, 1), true, true},
		{"total without prompt", strings.Replace(base, `"prompt_tokens":5,`, "", 1), true, true},
		{"cache detail without prompt", strings.Replace(base, `"prompt_tokens":5,`, `"prompt_tokens_details":{"cached_tokens":5},`, 1), true, true},
		{"negative prompt", strings.Replace(base, `"prompt_tokens":5`, `"prompt_tokens":-1`, 1), true, true},
		{"overflow without total", strings.Replace(base, `"prompt_tokens":5,"completion_tokens":2,"total_tokens":7`, `"prompt_tokens":9223372036854775807,"completion_tokens":2`, 1), true, false},
		{"wrong model", strings.Replace(base, model, "other", 1), false, false},
		{"missing model", chatOutput, false, false},
		{"ambiguous usage", strings.Replace(base, `"total_tokens":7`, `"total_tokens":9,"TOTAL_TOKENS":7`, 1), false, false},
		{"not complete", strings.Replace(base, `"finish_reason":"stop"`, `"finish_reason":null`, 1), false, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			calls, emits := 0, 0
			c := fixtureClient(t, nil, func(req *http.Request) (*http.Response, error) {
				calls++
				assertAPIRequest(t, req, http.MethodPost, "/v1/chat/completions", "Bearer fixture-token")
				input, _ := io.ReadAll(req.Body)
				if string(input) != body {
					t.Fatal("bound model or other approved input changed")
				}
				return fixtureResponse(200, tc.output), nil
			})
			emit := func([]byte) error { emits++; return nil }
			r, err := c.Native(t.Context(), []byte(body), false, false, emit)
			if calls != 1 || r.Complete != tc.deliver || (emits == 1) != tc.deliver || (err == nil) != tc.deliver || (r.Usage != nil) != tc.bill {
				t.Fatalf("calls=%d emits=%d result=%+v error=%v", calls, emits, r, err)
			}
			for _, unsupportedField := range []string{`"api_key":"caller"`, `"base_url":"https://example.invalid"`} {
				if _, err := c.Native(t.Context(), []byte(strings.TrimSuffix(body, "}")+","+unsupportedField+"}"), false, false, emit); !errors.Is(err, textstream.ErrRequest) || calls != 1 {
					t.Fatal("unsupported field reached upstream")
				}
			}
		})
	}
}

func TestChatRedirectionAndUncertainSubmitAreNotReplayed(t *testing.T) {
	for _, kind := range []string{"redirect", "transport"} {
		t.Run(kind, func(t *testing.T) {
			calls := 0
			c := fixtureClient(t, nil, func(req *http.Request) (*http.Response, error) {
				calls++
				if kind == "transport" {
					return nil, errors.New("sensitive underlying error")
				}
				resp := fixtureResponse(http.StatusTemporaryRedirect, "sensitive response")
				resp.Header.Set("Location", "https://unexpected.example.com/secret")
				return resp, nil
			})
			result, err := c.Native(t.Context(), []byte(chatInput), false, false, func([]byte) error { t.Fatal("unexpected emission"); return nil })
			if calls != 1 || result.Complete || err == nil || strings.Contains(err.Error(), "sensitive") || strings.Contains(err.Error(), "unexpected.example.com") {
				t.Fatalf("unsafe or replayed request: %d %+v %v", calls, result, err)
			}
			if kind == "redirect" && (!errors.Is(err, textstream.ErrStatus) || result.HTTPStatus != 307) {
				t.Fatalf("redirect classification missing: %+v %v", result, err)
			}
		})
	}
}

func TestSynchronousImageRequiresOneAllowedHTTPSResult(t *testing.T) {
	const input = `{"model":"gpt-image-2.6","prompt":"fixture","size":"1024x1024","response_format":"b64_json"}`
	const resultURL = "https://images.fixture.com/private?signature=fixture"
	var calls int
	c := fixtureClient(t, []string{"images.fixture.com"}, func(req *http.Request) (*http.Response, error) {
		calls++
		assertAPIRequest(t, req, http.MethodPost, "/v1/images/generations", "Bearer fixture-token")
		var fields map[string]json.RawMessage
		if err := json.NewDecoder(req.Body).Decode(&fields); err != nil || string(fields["n"]) != "1" || string(fields["response_format"]) != `"b64_json"` {
			t.Fatalf("incorrect image request: %v", err)
		}
		u := resultURL
		if calls == 2 {
			u = "http://images.fixture.com/private"
		}
		return fixtureResponse(200, `{"status":"completed","request_id":"image-request","data":[{"url":"`+u+`"}]}`), nil
	})
	first, err := c.CreateImage(t.Context(), json.RawMessage(input))
	if err != nil || first.ResultReference() != resultURL || first.RequestID != "image-request" || strings.Contains(first.String(), "signature") {
		t.Fatalf("unexpected image: %+v %v", first, err)
	}
	if result, err := c.CreateImage(t.Context(), json.RawMessage(input)); err != nil || result.ResultReference() != "http://images.fixture.com/private" || result.RequestID != "image-request" {
		t.Fatal("unsafe result accepted or receipt lost")
	}
	if _, err := c.CreateImage(t.Context(), json.RawMessage(`{"model":"gpt-image-2.6","prompt":"fixture","n":2}`)); !errors.Is(err, upstreammedia.ErrImageInput) || calls != 2 {
		t.Fatal("multi-image request reached upstream")
	}
}

func TestSynchronousImageAcceptsValidatedInlineBase64Result(t *testing.T) {
	var pngBytes bytes.Buffer
	if err := png.Encode(&pngBytes, image.NewRGBA(image.Rect(0, 0, 8, 8))); err != nil {
		t.Fatal(err)
	}
	encoded := base64.StdEncoding.EncodeToString(pngBytes.Bytes())
	calls := 0
	c := fixtureClient(t, nil, func(req *http.Request) (*http.Response, error) {
		calls++
		assertAPIRequest(t, req, http.MethodPost, "/v1/images/generations", "Bearer fixture-token")
		return fixtureResponse(200, `{"status":"completed","request_id":"inline-image-request","data":[{"b64_json":"`+encoded+`"}]}`), nil
	})
	result, err := c.CreateImage(t.Context(), json.RawMessage(`{"model":"gpt-image-2","prompt":"fixture","size":"1024x1024"}`))
	if err != nil || calls != 1 || result.RequestID != "inline-image-request" || result.ResultReference() != "" || !bytes.Equal(result.ImageBytes(), pngBytes.Bytes()) {
		t.Fatalf("validated inline image was not preserved: %v, calls=%d", err, calls)
	}
}

func TestSynchronousImageRejectsInvalidInlineBase64WithoutFallback(t *testing.T) {
	for _, data := range []string{
		`{"b64_json":"not-base64!"}`,
		`{"b64_json":"aGVsbG8="}`,
	} {
		t.Run(data, func(t *testing.T) {
			calls := 0
			c := fixtureClient(t, nil, func(*http.Request) (*http.Response, error) {
				calls++
				return fixtureResponse(200, `{"request_id":"inline-image-request","data":[`+data+`]}`), nil
			})
			result, err := c.CreateImage(t.Context(), json.RawMessage(`{"model":"gpt-image-2","prompt":"fixture","size":"1024x1024"}`))
			if !errors.Is(err, ErrResponse) || calls != 1 || result.RequestID != "inline-image-request" || len(result.ImageBytes()) != 0 || result.ResultReference() != "" {
				t.Fatalf("unsafe inline image accepted: %v, calls=%d", err, calls)
			}
		})
	}
}

func TestImageSubmitsOnceToOfficialMainDomainAndAcceptsItsResult(t *testing.T) {
	const endpoint = "https://xiaoxiao.lat/v1/images/generations"
	const resultURL = "https://xiaoxiao.lat/media/result.png"
	calls := 0
	c := fixtureClient(t, nil, func(req *http.Request) (*http.Response, error) {
		calls++
		if req.Method != http.MethodPost || req.URL.String() != endpoint || req.GetBody != nil {
			t.Fatalf("unexpected submit: %s %s", req.Method, req.URL)
		}
		return fixtureResponse(200, `{"status":"completed","request_id":"image-request","data":[{"url":"`+resultURL+`"}]}`), nil
	})
	result, err := c.CreateImage(t.Context(), json.RawMessage(`{"model":"gpt-image-2","prompt":"fixture","size":"1024x1024","quality":"standard"}`))
	if err != nil || result.ResultReference() != resultURL || calls != 1 {
		t.Fatalf("expected one official submit and a recognized result: %v, calls=%d", err, calls)
	}
}

func TestCompletedImageMayIncludeTaskMetadata(t *testing.T) {
	for _, tc := range []struct {
		status string
		ok     bool
	}{{"completed", true}, {"succeeded", true}, {"queued", false}, {"", false}} {
		c := fixtureClient(t, nil, func(*http.Request) (*http.Response, error) {
			return fixtureResponse(200, `{"status":"`+tc.status+`","task_id":"task_123","data":[{"url":"https://xiaoxiao.lat/media/result.png"}]}`), nil
		})
		result, err := c.CreateImage(t.Context(), json.RawMessage(`{"model":"gpt-image-2","prompt":"fixture","size":"1024x1024"}`))
		if (err == nil) != tc.ok || tc.ok && result.ResultReference() == "" {
			t.Errorf("status %q: result=%v err=%v", tc.status, result, err)
		}
	}
}

func TestImageAcceptsProviderFixedSizeAndQuality(t *testing.T) {
	c := fixtureClient(t, nil, func(*http.Request) (*http.Response, error) {
		return fixtureResponse(200, `{"model":"gpt-image-2","size":"1254x1254","quality":"high","data":[{"url":"https://xiaoxiao.lat/media/result.png"}]}`), nil
	})
	result, err := c.CreateImage(t.Context(), json.RawMessage(`{"model":"gpt-image-2","prompt":"fixture","size":"1024x1024","quality":"standard"}`))
	if err != nil || result.ResultReference() == "" {
		t.Fatalf("fixed provider parameters rejected: %v", err)
	}
}

func TestGenericSynchronousImageRejectsAsynchronousOrMultipleResults(t *testing.T) {
	const input = `{"model":"gpt-image-2.5","prompt":"fixture","size":"1024x1024"}`
	for _, result := range []string{
		`{"task_id":"still-running","data":[{"url":"https://api.xiaoxiao.lat/result.png"}]}`,
		`{"model":"other","data":[{"url":"https://api.xiaoxiao.lat/result.png"}]}`,
		`{"data":[],"DATA":[{"url":"https://api.xiaoxiao.lat/result.png"}]}`,
		`{"data":[{"url":"https://api.xiaoxiao.lat/1.png"},{"url":"https://api.xiaoxiao.lat/2.png"}]}`,
	} {
		calls := 0
		c := fixtureClient(t, nil, func(req *http.Request) (*http.Response, error) {
			calls++
			assertAPIRequest(t, req, http.MethodPost, "/v1/images/generations", "Bearer fixture-token")
			var fields map[string]json.RawMessage
			if err := json.NewDecoder(req.Body).Decode(&fields); err != nil || string(fields["model"]) != `"gpt-image-2.5"` || string(fields["n"]) != "1" || string(fields["response_format"]) != `"b64_json"` {
				t.Fatalf("incorrect request: %s (%v)", fields, err)
			}
			return fixtureResponse(200, result), nil
		})
		if got, err := c.CreateImage(t.Context(), []byte(input)); !errors.Is(err, ErrResponse) || calls != 1 || got.ResultReference() != "" {
			t.Fatalf("incorrect image result %v (%v), %d calls", got, err, calls)
		}
	}
}

func TestVideoSameTaskMetadataAndCredentiallessHandoff(t *testing.T) {
	const outputURL = "https://videos.fixture.com/result.mp4?fixture=signature"
	const output = `{"id":"video_fixture","status":"success","credits":12345,"outputs":[{"download_url":"` + outputURL + `","metadata":{"durationSeconds":4,"height":480}}]}`
	var poll string = output
	var calls, downloads int
	c := fixtureClient(t, []string{"videos.fixture.com"}, func(req *http.Request) (*http.Response, error) {
		calls++
		if req.Method == http.MethodPost {
			assertAPIRequest(t, req, http.MethodPost, "/v1/videos", "Bearer fixture-token")
			var fields map[string]json.RawMessage
			if err := json.NewDecoder(req.Body).Decode(&fields); err != nil || string(fields["seconds"]) != "4" || string(fields["resolution"]) != `"480p"` || string(fields["aspect_ratio"]) != `"16:9"` || fields["duration"] != nil {
				t.Fatal("video settings were not normalized")
			}
			return fixtureResponse(202, `{"id":"video_fixture","status":"queued"}`), nil
		}
		assertAPIRequest(t, req, http.MethodGet, "/v1/videos/video_fixture", "Bearer fixture-token")
		return fixtureResponse(200, poll), nil
	})
	c.fetchMedia = func(_ context.Context, model string, endpoint media.Endpoint, raw string, hosts []string) ([]byte, string, error) {
		downloads++
		if model != "h3-video" || endpoint != media.VideoGeneration || raw != outputURL {
			t.Fatal("unapproved download handoff")
		}
		return []byte("fixture-mp4"), "video/mp4", nil
	}
	result, err := c.CreateVideoTracked(t.Context(), json.RawMessage(`{"model":"h3-video","prompt":"fixture","duration":4}`))
	if err != nil || result.TaskID != "video_fixture" || result.Status != "queued" {
		t.Fatalf("bad submit result: %+v %v", result, err)
	}
	status, err := c.GetVideoStatus(t.Context(), result.TaskID)
	if err != nil || status.Status != "succeeded" || status.DurationSeconds != 4 || status.Height != 480 {
		t.Fatalf("bad poll result: %+v %v", status, err)
	}
	b, err := c.GetVideoContent(t.Context(), result.TaskID)
	if err != nil || string(b) != "fixture-mp4" || downloads != 1 {
		t.Fatalf("bad content: %q, %v", b, err)
	}
	for _, invalid := range []string{strings.ReplaceAll(output, "video_fixture", "mismatched")} {
		poll = invalid
		if _, err := c.GetVideoContent(t.Context(), result.TaskID); !errors.Is(err, ErrResponse) || downloads != 1 {
			t.Fatal("accepted unrelated or unsafe video result")
		}
	}
	poll = strings.ReplaceAll(output, `"durationSeconds":4`, `"durationSeconds":4.5`)
	if status, err := c.GetVideoStatus(t.Context(), result.TaskID); err != nil || status.DurationSeconds != 0 {
		t.Fatal("inferred or rounded unverified seconds")
	}
	prev := calls
	if _, err := c.GetVideoStatus(t.Context(), "../../models"); !errors.Is(err, upstreammedia.ErrVideoInput) || calls != prev {
		t.Fatal("invalid ID reached upstream")
	}
	for _, text := range []string{`"resolution":"720p"`, `"images":["https://outside.example.com/sample"]`, `"n":2`} {
		p := json.RawMessage(`{"model":"h3-video","prompt":"fixture","seconds":4,` + text + `}`)
		if _, err := c.CreateVideoTracked(t.Context(), p); !errors.Is(err, upstreammedia.ErrVideoInput) || calls != prev {
			t.Fatal("unsupported video settings contacted upstream")
		}
	}
}

func TestMediaAllowlistRejectsAmbiguousHosts(t *testing.T) {
	for _, hosts := range [][]string{{"*.fixture.com"}, {"127.0.0.1"}, {"fixture.com:443"}, {"https://fixture.com"}, {"a.fixture.com", "a.fixture.com"}} {
		if _, err := NewClientWithMediaHosts("fixture-token", hosts); !errors.Is(err, ErrMediaHosts) {
			t.Fatalf("invalid allowlist accepted: %q", hosts)
		}
	}
}

func TestCatalogImageSizesReachWireWithoutFallback(t *testing.T) {
	for _, size := range []string{"1024x1024", "1536x1024", "2048x2048", "1920x1080", "1024x1536", "2K", "4000x4000"} {
		calls := 0
		client := fixtureClient(t, nil, func(r *http.Request) (*http.Response, error) {
			calls++
			var fields map[string]json.RawMessage
			if json.NewDecoder(r.Body).Decode(&fields) != nil || stringField(fields["size"]) != size || string(fields["n"]) != "1" {
				t.Fatalf("unexpected image request for %s: %s", size, fields)
			}
			return fixtureResponse(200, `{"data":[{"url":"https://api.xiaoxiao.lat/result.png"}]}`), nil
		})
		if _, err := client.CreateImage(t.Context(), json.RawMessage(`{"model":"gpt-image-2.6","prompt":"fixture","size":"`+size+`"}`)); err != nil || calls != 1 {
			t.Fatalf("size %s: %d calls %v", size, calls, err)
		}
		for _, field := range []string{`"n":2`, `"Size":"4000x4000"`, `"vendor_config":{"image_url":"https://x.invalid"}`} {
			if _, err := client.CreateImage(t.Context(), json.RawMessage(`{"model":"gpt-image-2.6","prompt":"fixture",`+field+`}`)); !errors.Is(err, upstreammedia.ErrImageInput) || calls != 1 {
				t.Fatalf("blocked image field unexpectedly dispatched: %s %d %v", field, calls, err)
			}
		}
	}
}

func TestNativeImageForwardsOrdinaryExtensions(t *testing.T) {
	calls := 0
	client := fixtureClient(t, nil, func(req *http.Request) (*http.Response, error) {
		calls++
		assertAPIRequest(t, req, http.MethodPost, "/v1/images/generations", "Bearer fixture-token")
		var fields map[string]json.RawMessage
		if err := json.NewDecoder(req.Body).Decode(&fields); err != nil || string(fields["output_format"]) != `"png"` ||
			string(fields["vendor_config"]) != `{"strength":0.25,"style":["ink"]}` || string(fields["background"]) != `"transparent"` || string(fields["n"]) != "1" || string(fields["response_format"]) != `"b64_json"` {
			t.Fatalf("bad outgoing image controls: %s (%v)", fields, err)
		}
		return fixtureResponse(200, `{"data":[{"url":"https://api.xiaoxiao.lat/result.png"}]}`), nil
	})
	if _, err := client.CreateImage(t.Context(), json.RawMessage(`{"model":"gpt-image-2","prompt":"fixture","response_format":"b64_json","output_format":"png","background":"transparent","vendor_config":{"strength":0.25,"style":["ink"]}}`)); err != nil || calls != 1 {
		t.Fatalf("image forwarding: %d calls %v", calls, err)
	}
}

func TestSingleImageGenerationQualityReachesWireUnchanged(t *testing.T) {
	for _, diagnostic := range []bool{false, true} {
		calls := 0
		client := fixtureClient(t, nil, func(r *http.Request) (*http.Response, error) {
			calls++
			var fields map[string]json.RawMessage
			wantCount := "1"
			if calls == 3 && diagnostic {
				wantCount = "2"
			}
			if r.URL.Path != "/v1/images/generations" || json.NewDecoder(r.Body).Decode(&fields) != nil ||
				stringField(fields["quality"]) != "high" || string(fields["n"]) != wantCount ||
				!diagnostic && stringField(fields["response_format"]) != "b64_json" || fields["output_format"] != nil {
				t.Fatalf("bad outgoing settings: %s %v", r.URL.Path, fields)
			}
			if calls == 2 {
				return fixtureResponse(200, `{"data":[{"url":"https://api.xiaoxiao.lat/result.png"},{"url":"https://api.xiaoxiao.lat/result2.png"}]}`), nil
			}
			return fixtureResponse(200, `{"data":[{"url":"https://api.xiaoxiao.lat/result.png"}]}`), nil
		})
		submit := client.CreateImage
		if diagnostic {
			submit = func(ctx context.Context, raw json.RawMessage) (upstreammedia.ImageResult, error) {
				return client.ProbeImage(ctx, raw, nil)
			}
		}
		input := json.RawMessage(`{"model":"gpt-image-2.6","prompt":"fixture","quality":"high","n":1}`)
		if _, err := submit(t.Context(), input); err != nil || calls != 1 {
			t.Fatalf("single-image quality: %d calls %v", calls, err)
		}
		if _, err := submit(t.Context(), input); diagnostic && err != nil || !diagnostic && !errors.Is(err, ErrResponse) || calls != 2 {
			t.Fatalf("multiple response handling: %d calls %v", calls, err)
		}
		wantCalls := 2
		if diagnostic {
			wantCalls = 3
		}
		if _, err := submit(t.Context(), json.RawMessage(`{"model":"gpt-image-2.6","prompt":"fixture","quality":"high","n":2}`)); diagnostic && err != nil || !diagnostic && !errors.Is(err, upstreammedia.ErrImageInput) || calls != wantCalls {
			t.Fatalf("multiple output request sent: %d calls %v", calls, err)
		}
	}
}

func TestCatalogVideoAspectAndPromptBoundsReachWire(t *testing.T) {
	for _, ratio := range []string{"16:9", "9:16", "21:9", "4:3", "1:1", "3:4"} {
		calls := 0
		client := fixtureClient(t, nil, func(r *http.Request) (*http.Response, error) {
			calls++
			var fields map[string]json.RawMessage
			if json.NewDecoder(r.Body).Decode(&fields) != nil || stringField(fields["aspect_ratio"]) != ratio || string(fields["seconds"]) != "30" || stringField(fields["resolution"]) != "480p" {
				t.Fatalf("unexpected video request for %s: %s", ratio, fields)
			}
			return fixtureResponse(202, `{"id":"video_fixture","status":"queued"}`), nil
		})
		payload := func(chars int, aspect string) json.RawMessage {
			return json.RawMessage(`{"model":"h3-video","prompt":"` + strings.Repeat("剧", chars) + `","aspect_ratio":"` + aspect + `","seconds":30}`)
		}
		if _, err := client.CreateVideoTracked(t.Context(), payload(8000, ratio)); err != nil || calls != 1 {
			t.Fatalf("aspect %s: %d calls %v", ratio, calls, err)
		}
		for _, invalid := range []json.RawMessage{payload(8001, ratio), payload(1, "adaptive")} {
			if _, err := client.CreateVideoTracked(t.Context(), invalid); !errors.Is(err, upstreammedia.ErrVideoInput) || calls != 1 {
				t.Fatalf("unsupported video field reached upstream: %d %v", calls, err)
			}
		}
	}
}

func TestImageRequestsHaveNoTotalHTTPDeadline(t *testing.T) {
	for _, path := range []string{imageGenerationPath, imageEditPath} {
		t.Run(path, func(t *testing.T) {
			client := &Client{token: "fixture", http: &http.Client{Transport: roundTripFunc(func(req *http.Request) (*http.Response, error) {
				if _, ok := req.Context().Deadline(); ok {
					t.Error("image HTTP request has a total deadline")
				}
				return &http.Response{StatusCode: 200, Header: make(http.Header), Body: io.NopCloser(strings.NewReader(`{}`))}, nil
			})}}
			if _, _, err := client.request(context.Background(), http.MethodPost, path, []byte(`{}`)); err != nil {
				t.Fatal(err)
			}
		})
	}
}

func TestVideoSubmissionUsesCallerDeadlineAndPollingRemainsBounded(t *testing.T) {
	for _, tc := range []struct {
		method, path string
		wantDeadline time.Duration
	}{
		{http.MethodPost, "/v1/videos", time.Minute},
		{http.MethodGet, "/v1/videos/task", 15 * time.Second},
	} {
		t.Run(tc.method, func(t *testing.T) {
			ctx, cancel := context.WithTimeout(t.Context(), time.Minute)
			defer cancel()
			client := &Client{token: "fixture", http: &http.Client{Transport: roundTripFunc(func(req *http.Request) (*http.Response, error) {
				deadline, ok := req.Context().Deadline()
				if !ok || time.Until(deadline) > tc.wantDeadline || time.Until(deadline) < tc.wantDeadline-2*time.Second {
					t.Errorf("unexpected deadline: %v, %v", deadline, ok)
				}
				return &http.Response{StatusCode: 200, Header: make(http.Header), Body: io.NopCloser(strings.NewReader(`{}`))}, nil
			})}}
			if _, _, err := client.request(ctx, tc.method, tc.path, nil); err != nil {
				t.Fatal(err)
			}
		})
	}
}
