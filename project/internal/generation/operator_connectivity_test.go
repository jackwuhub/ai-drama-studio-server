package generation

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/url"
	"path"
	"strings"
	"testing"
	"time"

	"ai-drama-studio-server/internal/aicost"
	"ai-drama-studio-server/internal/aicosttest"
	"ai-drama-studio-server/internal/models"
	"ai-drama-studio-server/internal/modeltestfixture"
	"ai-drama-studio-server/internal/pricing"
	"ai-drama-studio-server/internal/tempassets"
	"ai-drama-studio-server/internal/textstream"
)

type connectivityTextMock struct {
	TextUpstream
	call func(string, []byte, func([]byte) error) (textstream.Result, error)
}

type connectivityLedgerStub struct{}

func (connectivityLedgerStub) ReconcileUsage(context.Context, string, string) (aicosttest.UsageSummary, error) {
	return aicosttest.UsageSummary{}, aicosttest.ErrUnreconciled
}

func TestConnectivityProbeNeverSubstitutesPrimaryForDedicatedScope(t *testing.T) {
	dedicated := models.AICostExitScope("image_generation", "group")
	target := models.OfferingConnectivityTarget{
		WireProtocol: "openai_images",
		Validation:   models.ValidationContract{Capability: "image_edit"},
		Activation: models.Activation{
			Capability: "image_edit", Endpoint: "image_edit", UpstreamModel: "gpt-image-2", CredentialScope: dedicated,
			Constraints: []byte(`{"aicost_billing":{"group":"group","quota_per_usd":500000}}`),
			Catalog:     []byte(`{"model_name":"gpt-image-2","model_type":"image","quota_type":1,"model_price":1,"enable_groups":["group"],"group_ratios":{"group":1}}`),
			Price:       pricing.Version{Rule: pricing.Rule{Unit: pricing.Request}},
			PriceSource: models.PriceSource{PriceMultiplier: "1"},
		},
	}
	primary, scoped := &aicost.Client{}, &aicost.Client{}
	s := &Service{Exits: map[string]UpstreamClients{PrimaryCredentialScope: {Media: primary, Ledger: connectivityLedgerStub{}}}}
	if _, err := s.executableConnectivityConfig(target); !errors.Is(err, ErrServiceUnavailable) {
		t.Fatalf("using a primary credential for a dedicated scope was not blocked: %v", err)
	}
	s.Exits[dedicated] = UpstreamClients{Media: scoped, Ledger: connectivityLedgerStub{}}
	config, err := s.executableConnectivityConfig(target)
	if err != nil || config.clients.media != scoped || config.target.Scope != dedicated {
		t.Fatalf("wrong executable scoped configuration: %v", err)
	}
	plan, err := newOperatorProbePlan(s, config, ProbeImageToImage)
	if err != nil || !plan.ReferenceImage || !bytes.Equal(plan.prepared.reference, validationReference) {
		t.Fatalf("saved image edit didn't use trusted fixed source: %v", err)
	}
	if _, err := newOperatorProbePlan(s, config, ProbeTextToImage); !errors.Is(err, ErrOperatorProbeMode) {
		t.Fatalf("saved image edit didn't bind its exact selected capability: %v", err)
	}
}

func (m connectivityTextMock) Native(_ context.Context, b []byte, anthropic, stream bool, emit func([]byte) error) (textstream.Result, error) {
	if anthropic || !stream {
		return textstream.Result{}, ErrAdmission
	}
	return m.call(wireOpenAIChat, b, emit)
}
func (m connectivityTextMock) StreamMessages(_ context.Context, b []byte, emit func([]byte) error) (textstream.Result, error) {
	return m.call(wireAnthropic, b, emit)
}
func (m connectivityTextMock) Responses(_ context.Context, b []byte, stream bool, emit func([]byte) error) (textstream.Result, error) {
	if !stream {
		return textstream.Result{}, ErrAdmission
	}
	return m.call(wireOpenAIResponses, b, emit)
}
func (m connectivityTextMock) Gemini(_ context.Context, b []byte, stream bool, emit func([]byte) error) (textstream.Result, error) {
	if !stream {
		return textstream.Result{}, ErrAdmission
	}
	return m.call(wireGeminiText, b, emit)
}

func TestConnectivityProbeUsesExactTextAdapterAndVerifiedOutput(t *testing.T) {
	for _, tc := range []struct{ wire, mustHave, frame string }{
		{wireOpenAIChat, `"messages"`, `{"choices":[{"delta":{"content":"fixture"}}]}`},
		{wireAnthropic, `"messages"`, `{"choices":[{"delta":{"content":"fixture"}}]}`},
		{wireOpenAIResponses, `"input"`, `{"type":"response.completed","response":{"status":"completed","output":[{"type":"message","role":"assistant","content":[{"type":"output_text","text":"fixture"}]}]}}`},
		{wireGeminiText, `"contents"`, `{"candidates":[{"content":{"parts":[{"text":"fixture"}]},"finishReason":"STOP"}]}`},
	} {
		t.Run(tc.wire, func(t *testing.T) {
			s := &Service{}
			posts := 0
			text := connectivityTextMock{call: func(wire string, b []byte, emit func([]byte) error) (textstream.Result, error) {
				posts++
				if wire != tc.wire || !bytes.Contains(b, []byte(tc.mustHave)) || !bytes.Contains(b, []byte("gemini-test")) {
					t.Fatalf("wrong request adapter: %s %s", wire, b)
				}
				return textstream.Result{Complete: true}, emit([]byte("data: " + tc.frame + "\n\n"))
			}}
			config := probeTestConfig(models.ValidationContract{Capability: "text", MaxOutputTokens: 32}, operatorProbeClients{})
			config.target.Model, config.target.Capability, config.target.LedgerPriced = "gemini-test", "text", true
			config.contract.MaxOutputTokens, config.contract.TextWireProtocols = 32, []string{tc.wire}
			config.connectivity, config.text = &operatorProbeConnectivity{}, text
			if !matchesConnectivityWire(config.target, config.contract, tc.wire) || matchesConnectivityWire(config.target, config.contract, "other") {
				t.Fatal("unexpected protocol binding")
			}
			plan, err := newOperatorProbePlan(s, config, ProbeText)
			if err != nil {
				t.Fatal(err)
			}
			var last OperatorProbeUpdate
			s.runOperatorProbe(t.Context(), plan, time.Second, 0, time.Millisecond, func(u OperatorProbeUpdate) { last = u })
			if posts != 0 || last.Stage != "failed" || plan.prepared.verified.Load() {
				t.Fatal("unreserved plan submitted or recorded evidence")
			}
			config.connectivity.receipt = strings.Repeat("a", 64)
			s.runOperatorProbe(t.Context(), plan, time.Second, 0, time.Millisecond, func(u OperatorProbeUpdate) { last = u })
			if posts != 1 || last.Stage != "succeeded" || last.Text != "fixture" || !plan.prepared.verified.Load() || last.BillingStatus != "unavailable" {
				t.Fatalf("outcome %+v, posts %d", last, posts)
			}
		})
	}
}

func TestConnectivityProbeBlocksIncompatibleVideoDuration(t *testing.T) {
	s := &Service{}
	spec := models.ValidationContract{Capability: "video_generation", Parameters: map[string]pricing.ParameterSpec{
		"count": {Minimum: 1, Maximum: 1},
	}}
	config := probeTestConfig(spec, operatorProbeClients{})
	config.connectivity = &operatorProbeConnectivity{}
	if _, err := newOperatorProbePlan(s, config, ProbeTextToVideo); !errors.Is(err, models.ErrActivationConfiguration) {
		t.Fatalf("incompatible frozen duration must not be bypassed: %v", err)
	}
	config.validation.Parameters["count"] = pricing.ParameterSpec{Minimum: 5, Maximum: 15}
	plan, err := newOperatorProbePlan(s, config, ProbeTextToVideo)
	if err != nil || string(plan.prepared.body["duration"]) != "5" {
		t.Fatalf("usable configured video: %v", err)
	}
}

func TestConnectivityUpscaleUsesTrustedSignedSource(t *testing.T) {
	const upstreamModel = "火山-超分-1080p"
	s := &Service{}
	config := probeTestConfig(models.ValidationContract{Capability: "video_generation"}, operatorProbeClients{})
	config.target.Model, config.target.Capability = upstreamModel, "video_generation"
	config.contract.VideoUpscale = models.VideoUpscaleResolution(upstreamModel)
	config.contract.MediaInputTransport = "url"
	config.contract.RawVideoSources = map[string]int{"videos": 1}
	config.connectivity = &operatorProbeConnectivity{operator: "11111111-1111-4111-8111-111111111111", receipt: strings.Repeat("a", 64)}
	if _, err := newOperatorUpscalePlan(s, config, ""); !errors.Is(err, ErrOperatorProbeSource) {
		t.Fatalf("missing source hosting: %v", err)
	}
	store, err := tempassets.New(tempassets.Config{Dir: path.Join(t.TempDir(), "assets"), PublicOrigin: "https://assets.example.com", Secret: bytes.Repeat([]byte("s"), 32), TTL: time.Hour, Grace: time.Minute})
	if err != nil {
		t.Fatal(err)
	}
	s.TemporaryAssets = store
	var signed *url.URL
	config.clients.media = mockProbeMedia{
		videoCreate: func(_ context.Context, b json.RawMessage) (aicost.VideoResult, error) {
			var payload struct {
				Model, Resolution string
				FPS               int
				Videos            []string
			}
			if json.Unmarshal(b, &payload) != nil || payload.Model != upstreamModel || payload.Resolution != "1080p" || payload.FPS != 30 || len(payload.Videos) != 1 ||
				bytes.Contains(b, []byte("prompt")) || bytes.Contains(b, []byte("duration")) || bytes.Contains(b, []byte(config.connectivity.operator)) {
				t.Fatalf("wrong upscale wire: %s", b)
			}
			signed, err = url.Parse(payload.Videos[0])
			if err != nil || signed.Scheme != "https" || signed.Host != "assets.example.com" {
				t.Fatalf("not a signed temporary HTTPS source: %s", payload.Videos[0])
			}
			q := signed.Query()
			f, _, err := store.Open(path.Base(signed.Path), q.Get("expires"), q.Get("signature"))
			if err != nil {
				t.Fatal(err)
			}
			defer f.Close()
			data, err := io.ReadAll(f)
			if err != nil || !bytes.Equal(data, modeltestfixture.Video()) {
				t.Fatal("wrong synthetic source")
			}
			return aicost.VideoResult{TaskID: "test-upscale", Status: "completed"}, nil
		},
		videoBytes: func(context.Context, string) ([]byte, error) { return modeltestfixture.Video(), nil },
	}
	plan, err := newOperatorProbePlan(s, config, "")
	if err != nil || plan.Mode != ProbeVideoUpscale || !plan.ReferenceVideo || plan.Prompt != "" {
		t.Fatalf("fixture plan: %+v, %v", plan, err)
	}
	var last OperatorProbeUpdate
	s.runOperatorProbe(t.Context(), plan, time.Second, 0, time.Millisecond, func(u OperatorProbeUpdate) { last = u })
	if last.Stage != "succeeded" || last.MIME != "video/mp4" || signed == nil {
		t.Fatalf("test did not validate output: %s", last.Stage)
	}
	q := signed.Query()
	if _, _, err := store.Open(path.Base(signed.Path), q.Get("expires"), q.Get("signature")); !errors.Is(err, tempassets.ErrNotFound) {
		t.Fatal("completed source was not discarded")
	}
}
