package generation

import (
	"bytes"
	"encoding/base64"
	"encoding/json"
	"errors"
	"image"
	"image/color"
	"image/png"
	"testing"
	"time"

	"ai-drama-studio-server/internal/models"
	"ai-drama-studio-server/internal/pricing"
	"ai-drama-studio-server/internal/textstream"
	"ai-drama-studio-server/internal/wallet"
)

func fixture(t *testing.T) Admission {
	t.Helper()
	now := time.Date(2026, 12, 15, 0, 0, 0, 0, time.UTC)
	v := pricing.Version{ID: "price-1", OfferingID: "model-1", Number: 1, EffectiveAt: now.Add(-time.Hour),
		Rule: pricing.Rule{Unit: pricing.Token, Per1000000UncachedInput: "1000", Per1000000Output: "2000", Per1000000CacheRead: "0", Per1000000CacheWrite: "0"}}
	q, err := pricing.NewQuote(v, pricing.Usage{UncachedInput: 2, Output: 1}, pricing.Usage{UncachedInput: 100, Output: 100}, now, now.Add(time.Minute))
	if err != nil {
		t.Fatal(err)
	}
	m := models.Offering{ID: "model-1", PublicModelID: "public-text", UpstreamModelID: "upstream-text", DisplayName: "Public Text Model",
		Status: "published", PublishedAt: now.Add(-time.Hour), SourceSnapshotID: "snapshot-1", SourceReviewed: true,
		PublicCopyReviewed: true, UpstreamVisible: true, CredentialScope: "server-scope",
		Pricing: models.Pricing{VersionID: v.ID, Unit: "token", PublicRule: "reviewed", MaxPoints: "1.000000",
			EffectiveAt: now.Add(-time.Hour), ConversionVerified: true, UpperBoundVerified: true, PublicCopyReviewed: true},
		Capabilities: []models.Capability{{Kind: "text", Endpoint: "/v1/chat/completions", AdapterReviewed: true,
			ContractPassed: true, PublicParameters: map[string]any{"max_tokens": 100}, TestedAt: now.Add(-2 * time.Hour)}},
		Evidence: []models.TestEvidence{{UpstreamRequestID: "request-1", CredentialScope: "server-scope", UpstreamModelID: "upstream-text",
			Endpoint: "/v1/chat/completions", UsageReconciled: true, ResultVerified: true, TestedAt: now.Add(-time.Hour)}},
	}
	return Admission{UserID: "user-1", OfferingID: m.ID, QuoteID: "quote-1", MembershipActive: true,
		Model: m, Price: v, Quote: q, QuoteOwner: true, QuoteParametersMatch: true, Now: now}
}

func TestNativeVideoReferenceArrayRetainsSingleImage(t *testing.T) {
	body := map[string]json.RawMessage{}
	putVideoReference(body, dispatchContract{VideoReferenceImage: true, VideoImageField: "images"}, []byte{1, 2, 3}, "png")
	if string(body["images"]) != `["data:image/png;base64,AQID"]` || body["image"] != nil {
		t.Fatalf("unexpected reference fields: %v", body)
	}
}

func TestPrepareImageEditForQuoteAndReplay(t *testing.T) {
	prepare := func(shade uint8) (PostpayRequest, []byte) {
		t.Helper()
		var data bytes.Buffer
		canvas := image.NewGray(image.Rect(0, 0, 1, 1))
		canvas.SetGray(0, 0, color.Gray{Y: shade})
		if err := png.Encode(&data, canvas); err != nil {
			t.Fatal(err)
		}
		input, err := json.Marshal(map[string]any{"prompt": "edit this", "image": base64.StdEncoding.EncodeToString(data.Bytes()), "size": "1024x1024"})
		if err != nil {
			t.Fatal(err)
		}
		body, admission, err := prepareGeneration(SubmitRequest{Capability: "image_edit", Body: input})
		if err != nil {
			t.Fatal(err)
		}
		decoded, extension, err := decodeEditImage(body["image"])
		if err != nil || extension != "png" || !bytes.Equal(decoded, data.Bytes()) {
			t.Fatalf("invalid decoded reference, extension %q, error %v", extension, err)
		}
		return admission, decoded
	}
	first, _ := prepare(1)
	retry, _ := prepare(1)
	changed, _ := prepare(2)
	if first.Endpoint != "image_edit" || string(first.RequestParameters) != `{"size":"1024x1024"}` || !bytes.Equal(first.RequestParameters, changed.RequestParameters) {
		t.Fatalf("wrong edit endpoint or quote parameters: %q, %s", first.Endpoint, first.RequestParameters)
	}
	if first.RequestFingerprint != retry.RequestFingerprint || first.RequestFingerprint == changed.RequestFingerprint {
		t.Fatal("image edit replay identity does not follow the reference bytes")
	}
	for _, input := range []json.RawMessage{nil, json.RawMessage(`null`), json.RawMessage(`"https://example.test/image.png"`), json.RawMessage(`"AQID"`)} {
		if _, _, err := decodeEditImage(input); !errors.Is(err, ErrStoreInput) {
			t.Fatalf("invalid reference %s accepted: %v", input, err)
		}
	}
}

func TestImageEditUsesImageExitScope(t *testing.T) {
	const group = "image-group"
	scope := models.AICostExitScope("image_generation", group)
	if !models.MatchesAICostExitScope(scope, "image_edit", group) || models.MatchesAICostExitScope(scope, "image_edit", "other-group") ||
		models.MatchesAICostExitScope(scope, "video_generation", group) {
		t.Fatal("image edit exit scope must match the configured image group")
	}
}

func TestGeminiNativeContractAppliesOnlyToImageCapabilities(t *testing.T) {
	d := dispatchRecord{
		Scope:       PrimaryCredentialScope,
		Constraints: json.RawMessage(`{"image_wire_protocol":"gemini_generate_content","aicost_billing":{"group":"Group","quota_per_usd":1000}}`),
		Catalog:     json.RawMessage(`{"model_name":"gemini-3-pro-image-preview","model_type":"language","quota_type":1,"model_price":0.01,"enable_groups":["Group"],"group_ratios":{"Group":1}}`),
	}
	for _, capability := range []string{"image_generation", "image_edit"} {
		d.Capability = capability
		contract, upstream, err := readContract(d)
		if err != nil || upstream.Unit() != pricing.Request || contract.ImageWireProtocol != "gemini_generate_content" {
			t.Fatalf("%s: incorrect Gemini contract: %+v, %v", capability, contract, err)
		}
	}
	for _, capability := range []string{"text", "video_generation"} {
		d.Capability = capability
		if _, _, err := readContract(d); !errors.Is(err, ErrAdmission) {
			t.Fatalf("%s: unexpected dispatch decision %v", capability, err)
		}
	}
}

func TestVideoReferenceIsBoundToReplayAndNotTheQuote(t *testing.T) {
	prepare := func(reference string) (map[string]json.RawMessage, PostpayRequest) {
		t.Helper()
		input, err := json.Marshal(map[string]any{"prompt": "animate", "duration": 5, "image": reference})
		if err != nil {
			t.Fatal(err)
		}
		body, admission, err := prepareGeneration(SubmitRequest{Capability: "video_generation", Body: input})
		if err != nil {
			t.Fatal(err)
		}
		return body, admission
	}
	body, first := prepare("first-reference")
	_, second := prepare("second-reference")
	if string(body["image"]) != `"first-reference"` || string(first.RequestParameters) != `{"count":5}` ||
		!bytes.Equal(first.RequestParameters, second.RequestParameters) || first.RequestFingerprint == second.RequestFingerprint {
		t.Fatal("video reference must remain in the request fingerprint without becoming a quote parameter")
	}
}

func TestDispatchCredentialScope(t *testing.T) {
	exitText := new(textstream.Client)
	primaryText := new(textstream.Client)
	const capability = "text"
	scope := models.AICostExitScope(capability, "Group")
	if scope != "aicost-exit:text:Group" {
		t.Fatalf("unexpected exit scope %q", scope)
	}
	s := Service{CredentialScope: PrimaryCredentialScope, Text: primaryText,
		Exits: map[string]UpstreamClients{scope: {Text: exitText}}}
	d := dispatchRecord{
		Capability:  capability,
		Scope:       scope,
		Constraints: json.RawMessage(`{"aicost_billing":{"group":"Group","quota_per_usd":1000}}`),
		Catalog:     json.RawMessage(`{"model_name":"text","model_type":"language","quota_type":0,"model_ratio":0.5,"completion_ratio":2,"enable_groups":["Group"],"group_ratios":{"Group":0.5}}`),
	}
	if _, _, err := readContract(d); err != nil {
		t.Fatal(err)
	}
	if clients, ok := s.upstreamClients(d.Scope); !ok || clients.Text != exitText {
		t.Fatal("exit scope resolved to the wrong client")
	}
	d.Capability = "image_generation"
	if _, _, err := readContract(d); !errors.Is(err, ErrAdmission) {
		t.Fatalf("mismatched capability: %v", err)
	}
	d.Capability = capability
	d.Scope = models.AICostExitScope(capability, "group")
	if _, _, err := readContract(d); !errors.Is(err, ErrAdmission) {
		t.Fatalf("mismatched billing group: %v", err)
	}
	if _, ok := s.upstreamClients(d.Scope); ok {
		t.Fatal("unknown exit scope resolved to a client")
	}
	d.Scope = PrimaryCredentialScope
	if _, _, err := readContract(d); err != nil {
		t.Fatal(err)
	}
	if clients, ok := s.upstreamClients(d.Scope); !ok || clients.Text != primaryText {
		t.Fatal("primary scope resolved to the wrong client")
	}
}

func TestPlanFailClosed(t *testing.T) {
	base := fixture(t)
	plan, err := Plan(base)
	if err != nil || plan.MaxPoints.String() != "0.300000" {
		t.Fatalf("approved plan %+v: %v", plan, err)
	}
	checks := map[string]func(*Admission){
		"membership":          func(a *Admission) { a.MembershipActive = false },
		"review":              func(a *Admission) { a.Model.SourceReviewed = false },
		"capability evidence": func(a *Admission) { a.Model.Evidence = nil },
		"price review":        func(a *Admission) { a.Model.Pricing.ConversionVerified = false },
		"quote ownership":     func(a *Admission) { a.QuoteOwner = false },
		"request fingerprint": func(a *Admission) { a.QuoteParametersMatch = false },
		"quote replay":        func(a *Admission) { a.QuoteConsumed = true },
		"quote expiry":        func(a *Admission) { a.Now = a.Quote.ExpiresAt },
		"price identity":      func(a *Admission) { a.Price.ID = "different" },
		"under-reserve":       func(a *Admission) { a.Quote.MaxPoints, _ = wallet.ParseAmount("0.000000") },
		"public cap":          func(a *Admission) { a.Model.Pricing.MaxPoints = "0.100000" },
		"key whitelist":       func(a *Admission) { a.KeyID = "key-1"; a.KeyActive = true },
		"key inactive":        func(a *Admission) { a.KeyID = "key-1"; a.KeyAllowsOffering = true },
	}
	for name, change := range checks {
		t.Run(name, func(t *testing.T) {
			a := base
			change(&a)
			if _, err := Plan(a); !errors.Is(err, ErrAdmission) {
				t.Fatalf("expected rejection, got %v", err)
			}
		})
	}
	key := base
	key.KeyID, key.KeyActive, key.KeyAllowsOffering = "key-1", true, true
	if _, err := Plan(key); err != nil {
		t.Fatalf("allowed key: %v", err)
	}
}

func TestTextUsageCacheWriteAliases(t *testing.T) {
	for _, tc := range []struct {
		name    string
		details string
		wantErr bool
	}{
		{"creation", `{"cached_tokens":85,"cached_creation_tokens":179}`, false},
		{"write", `{"cached_tokens":85,"cache_write_tokens":179}`, false},
		{"both agree", `{"cached_tokens":85,"cache_write_tokens":179,"cached_creation_tokens":179}`, false},
		{"disagree", `{"cached_tokens":85,"cache_write_tokens":178,"cached_creation_tokens":179}`, true},
		{"overlap", `{"cached_tokens":85,"cached_creation_tokens":197}`, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			usage, err := textUsage(textstream.Result{Complete: true, Usage: &textstream.Usage{
				PromptTokens: 281, CompletionTokens: 3, TotalTokens: 284,
				Raw: []byte(`{"prompt_tokens_details":` + tc.details + `}`),
			}})
			if tc.wantErr {
				if !errors.Is(err, ErrEvidence) {
					t.Fatalf("expected invalid usage evidence, got %v", err)
				}
				return
			}
			want := pricing.Usage{UncachedInput: 17, Output: 3, CacheRead: 85, CacheWrite: 179}
			if err != nil || usage != want {
				t.Fatalf("usage = %+v, error = %v, want %+v", usage, err, want)
			}
		})
	}
}

func TestStreamUnknownAndTrustedSettlement(t *testing.T) {
	a := fixture(t)
	j := Job{Phase: Queued, JobID: "job-1", CallID: "call-1", ReservationID: "reserve-1", UserID: a.UserID, Price: a.Price, Quote: a.Quote}
	check := func(event Event, e Evidence, phase Phase, action Action) {
		t.Helper()
		d, err := Advance(j, event, e)
		if err != nil || d.Phase != phase || d.Action != action {
			t.Fatalf("%s from %s: %+v %v", event, j.Phase, d, err)
		}
		j.Phase = d.Phase
	}
	check(Claim, Evidence{}, Submitting, Hold)
	check(Accepted, Evidence{CallID: j.CallID}, Running, Hold)
	check(Uncertain, Evidence{}, SubmitUnknown, Hold) // partial SSE or lost connection
	if _, err := Advance(j, Claim, Evidence{}); !errors.Is(err, ErrTransition) {
		t.Fatalf("blind resubmit permitted: %v", err)
	}
	check(ReconcileUsage, Evidence{CallID: j.CallID, ResultComplete: true}, SubmitUnknown, Hold)
	check(ReconcileUsage, Evidence{CallID: j.CallID, ResultComplete: true, UsageVerified: true,
		Usage: pricing.Usage{UncachedInput: 2, Output: 1}}, Succeeded, Settle)
	if _, err := Advance(j, ReconcileUsage, Evidence{CallID: j.CallID, ResultComplete: true, UsageVerified: true}); !errors.Is(err, ErrTransition) {
		t.Fatalf("finalized job changed: %v", err)
	}
}

func TestNoResultAndUntrustedUsage(t *testing.T) {
	a := fixture(t)
	makeJob := func() Job {
		return Job{Phase: Running, JobID: "job", CallID: "call", ReservationID: "reserve", UserID: "user", Quote: a.Quote, Price: a.Price}
	}
	for _, e := range []Evidence{{CallID: "call"}, {CallID: "other", NoResultVerified: true},
		{CallID: "call", NoResultVerified: true, ResultComplete: true},
		{CallID: "call", NoResultVerified: true, UsageVerified: true}} {
		if _, err := Advance(makeJob(), NoResult, e); err == nil {
			t.Fatalf("untrusted no-result release: %+v", e)
		}
	}
	d, err := Advance(makeJob(), NoResult, Evidence{CallID: "call", NoResultVerified: true})
	if err != nil || d.Phase != Failed || d.Action != Release {
		t.Fatalf("authoritative failure: %+v %v", d, err)
	}
	for _, e := range []Evidence{{CallID: "call", UsageVerified: true},
		{CallID: "call", ResultComplete: true},
		{CallID: "call", ResultComplete: true, UsageVerified: true, Usage: pricing.Usage{Output: 101}}} {
		d, err := Advance(makeJob(), Complete, e)
		if err != nil || d.Phase != SubmitUnknown || d.Action != Hold {
			t.Fatalf("premature settlement: %+v %v", d, err)
		}
	}
	d, err = Advance(makeJob(), Complete, Evidence{CallID: "call", ResultComplete: true, UsageVerified: true,
		Usage: pricing.Usage{UncachedInput: 2, Output: 1}})
	if err != nil || d.Phase != Succeeded || d.Points.String() != "0.004000" {
		t.Fatalf("trusted settlement %+v: %v", d, err)
	}
}

func TestReconciliationStateMachine(t *testing.T) {
	a := fixture(t)
	usage := pricing.Usage{UncachedInput: 2, Output: 1}
	verified := Evidence{CallID: "call-1", ResultComplete: true, UsageVerified: true, Usage: usage}
	type step struct {
		event  Event
		proof  Evidence
		phase  Phase
		action Action
		err    error
	}
	tests := []struct {
		name  string
		steps []step
	}{
		{"unknown result requires verified usage", []step{
			{Claim, Evidence{}, Submitting, Hold, nil},
			{Accepted, Evidence{CallID: "call-1"}, Running, Hold, nil},
			{Uncertain, Evidence{}, SubmitUnknown, Hold, nil},
			{ReconcileUsage, Evidence{CallID: "call-1", ResultComplete: true, Usage: usage}, SubmitUnknown, Hold, nil},
			{ReconcileUsage, verified, Succeeded, Settle, nil},
			{ReconcileUsage, verified, "", "", ErrTransition},
			{NoResult, Evidence{CallID: "call-1", NoResultVerified: true}, "", "", ErrTransition},
		}},
		{"unknown over maximum stays held", []step{
			{Claim, Evidence{}, Submitting, Hold, nil},
			{Uncertain, Evidence{}, SubmitUnknown, Hold, nil},
			{ReconcileUsage, Evidence{CallID: "call-1", ResultComplete: true, UsageVerified: true,
				Usage: pricing.Usage{Output: 101}}, SubmitUnknown, Hold, nil},
			{ReconcileUsage, verified, Succeeded, Settle, nil},
		}},
		{"wrong call cannot settle or release", []step{
			{Claim, Evidence{}, Submitting, Hold, nil},
			{Uncertain, Evidence{}, SubmitUnknown, Hold, nil},
			{ReconcileUsage, Evidence{CallID: "other", ResultComplete: true, UsageVerified: true, Usage: usage}, "", "", ErrEvidence},
			{NoResult, Evidence{CallID: "other", NoResultVerified: true}, "", "", ErrEvidence},
			{ReconcileUsage, verified, Succeeded, Settle, nil},
		}},
		{"no result must be confirmed", []step{
			{Claim, Evidence{}, Submitting, Hold, nil},
			{Uncertain, Evidence{}, SubmitUnknown, Hold, nil},
			{NoResult, Evidence{CallID: "call-1"}, "", "", ErrEvidence},
			{NoResult, Evidence{CallID: "call-1", NoResultVerified: true}, Failed, Release, nil},
			{NoResult, Evidence{CallID: "call-1", NoResultVerified: true}, "", "", ErrTransition},
			{ReconcileUsage, verified, "", "", ErrTransition},
		}},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			job := Job{Phase: Reserved, JobID: "job-1", CallID: "call-1", ReservationID: "reserve-1",
				UserID: a.UserID, Price: a.Price, Quote: a.Quote}
			for i, s := range tc.steps {
				before := job.Phase
				d, err := Advance(job, s.event, s.proof)
				if s.err != nil {
					if !errors.Is(err, s.err) || d.Phase != "" || d.Action != "" || d.Points.Sign() != 0 || job.Phase != before {
						t.Fatalf("step %d %s from %s: decision %+v, error %v; want %v and unchanged phase", i, s.event, before, d, err, s.err)
					}
					continue
				}
				if err != nil || d.Phase != s.phase || d.Action != s.action {
					t.Fatalf("step %d %s from %s: decision %+v, error %v; want %s/%s", i, s.event, before, d, err, s.phase, s.action)
				}
				if s.action == Settle && d.Points.String() != "0.004000" {
					t.Fatalf("step %d settlement points %s, want 0.004000", i, d.Points)
				}
				if s.action != Settle && d.Points.String() != "0.000000" {
					t.Fatalf("step %d %s unexpectedly charges %s", i, s.action, d.Points)
				}
				job.Phase = d.Phase
			}
		})
	}
}

func TestObserveTextNeverTrustsTransportUsage(t *testing.T) {
	for _, tc := range []struct {
		name   string
		result textstream.Result
		err    error
		want   Event
	}{
		{"partial frames", textstream.Result{Frames: 3, Usage: &textstream.Usage{TotalTokens: 9}}, nil, Uncertain},
		{"interrupted prefix", textstream.Result{Frames: 1, Usage: &textstream.Usage{TotalTokens: 9}}, textstream.ErrResponse, Uncertain},
		// The transport observed [DONE] but correctly withheld Complete because EOF failed.
		{"done without normal EOF", textstream.Result{Frames: 3, Usage: &textstream.Usage{TotalTokens: 9}}, textstream.ErrResponse, Uncertain},
		{"delivery error", textstream.Result{Complete: true, Usage: &textstream.Usage{TotalTokens: 9}}, textstream.ErrDelivery, Uncertain},
		{"done no usage", textstream.Result{Complete: true}, nil, Complete},
		{"done with usage", textstream.Result{Complete: true, Usage: &textstream.Usage{TotalTokens: 9}}, nil, Complete},
	} {
		t.Run(tc.name, func(t *testing.T) {
			event, evidence := ObserveText("call", tc.result, tc.err)
			if event != tc.want || evidence.CallID != "call" || evidence.UsageVerified || evidence.NoResultVerified ||
				evidence.Usage != (pricing.Usage{}) || evidence.ResultComplete != (tc.want == Complete) {
				t.Fatalf("event %s evidence %+v", event, evidence)
			}
			// Transport-only observations, including a delivered prefix or [DONE]
			// without clean EOF, never authorize wallet settlement on their own.
			a := fixture(t)
			job := Job{Phase: Running, JobID: "job-1", CallID: "call", ReservationID: "reserve-1",
				UserID: a.UserID, Quote: a.Quote, Price: a.Price}
			d, err := Advance(job, event, evidence)
			if err != nil || d.Phase != SubmitUnknown || d.Action != Hold || d.Points.String() != "0.000000" {
				t.Fatalf("transport observation produced wallet action: %+v, %v", d, err)
			}
		})
	}
}
