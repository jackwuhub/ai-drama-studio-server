package generation

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"net"
	"testing"
	"time"

	"ai-drama-studio-server/internal/jobs"
	"ai-drama-studio-server/internal/models"
	"ai-drama-studio-server/internal/pricing"
	"ai-drama-studio-server/internal/upstreammedia"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
)

func rawMediaObject(t *testing.T, s string) map[string]json.RawMessage {
	t.Helper()
	m, err := DecodeRawMediaObject([]byte(s))
	if err != nil {
		t.Fatal(err)
	}
	return m
}

func TestRawMediaRejectsDuplicateAndTrailingInput(t *testing.T) {
	for _, raw := range []string{`{"model":"m","model":"other"}`, `{"model":"m","\u006dodel":"other"}`, `{} {}`, `[]`, `null`} {
		if _, err := DecodeRawMediaObject([]byte(raw)); !errors.Is(err, ErrStoreInput) {
			t.Fatalf("accepted %q: %v", raw, err)
		}
	}
}

func TestRawImageEditBindsPrivateReferencesWithoutChangingBillingParams(t *testing.T) {
	img := base64.StdEncoding.EncodeToString(configuredProbePNG(t))
	array, _ := json.Marshal([]string{img, img})
	body, _ := json.Marshal(map[string]json.RawMessage{"images": array, "n": json.RawMessage(`1`), "prompt": json.RawMessage(`"fixture"`)})
	req := SubmitRequest{Capability: "image_edit", ModelID: "fixture", Body: body, rawMedia: RawImageEdit}
	_, admission, err := prepareGeneration(req)
	if err != nil || string(admission.RequestParameters) != `{"n":1}` {
		t.Fatalf("wrong billing parameters: %s %v", admission.RequestParameters, err)
	}
	refs, err := decodeRawImageReferences(nil, array)
	if err != nil || len(refs) != 2 {
		t.Fatalf("references=%d %v", len(refs), err)
	}
	if _, err := decodeRawImageReferences(json.RawMessage(`"also-present"`), array); !errors.Is(err, ErrStoreInput) {
		t.Fatalf("mixed scalar/array: %v", err)
	}
	contract := dispatchContract{PlatformImageUpload: &models.VideoUploadInput{MaxCount: 2, MaxBytes: 1024, MIMETypes: []string{"image/png"}}}
	if err := validatePublishedImageReferences(refs, contract); err != nil {
		t.Fatal(err)
	}
	contract.PlatformImageUpload.MaxCount = 1
	if err := validatePublishedImageReferences(refs, contract); !errors.Is(err, ErrAdmission) {
		t.Fatalf("slot cap bypassed: %v", err)
	}
	contract.PlatformImageUpload.MaxCount = 2
	contract.MediaInputTransport = "url"
	if err := validatePublishedImageReferences(refs, contract); !errors.Is(err, ErrAdmission) {
		t.Fatalf("URL mode accepted multipart array: %v", err)
	}
}

func TestImageGenerationDoesNotSilentlyDiscardReference(t *testing.T) {
	for _, protocol := range []RawMediaProtocol{""} {
		for _, field := range []string{"image", "images", "image[]"} {
			body, _ := json.Marshal(map[string]any{"prompt": "draw", field: "fixture"})
			if _, _, err := prepareGeneration(SubmitRequest{Capability: "image_generation", Body: body, rawMedia: protocol}); !errors.Is(err, ErrStoreInput) {
				t.Fatalf("%q accepted reference %q: %v", protocol, field, err)
			}
		}
	}
}

func TestRawVideoQuoteSeparatesSecretsAndBindsDuration(t *testing.T) {
	const raw = `{"prompt":"move","seconds":5,"aspect_ratio":"16:9","images":["https://cdn.example.com/foo.png?ticket=secret"]}`
	request := SubmitRequest{UserID: testUser, KeyID: testKey, ModelID: "public", Capability: "video_generation", Body: json.RawMessage(raw), rawMedia: RawVideo, autoQuote: true}
	body, intent, err := prepareGeneration(request)
	if err != nil || string(body["seconds"]) != "5" || string(intent.RequestParameters) != `{"aspect_ratio":"16:9","count":5}` {
		t.Fatalf("body/persisted parameters not separated: %#v %#v %v", body, intent, err)
	}
	params, err := rawMediaQuoteParameters(request.Capability, intent.RequestParameters, map[string]pricing.ParameterSpec{
		"count": {Minimum: 3, Maximum: 6}, "resolution": {Values: []string{"720p"}},
	})
	if err != nil || string(params) != `{"count":5,"resolution":"720p"}` {
		t.Fatalf("normalized parameters %q: %v", params, err)
	}
	for _, rawCount := range []string{`1`, `4`, `16`, `31`, `5.0`} {
		input := json.RawMessage(`{"count":` + rawCount + `}`)
		if _, err := rawMediaQuoteParameters("video_generation", input, map[string]pricing.ParameterSpec{"count": {Minimum: 5, Maximum: 15}}); err == nil {
			t.Errorf("accepted video duration %s outside 5–15s policy", rawCount)
		}
	}
	request.Body = json.RawMessage(`{"prompt":"move","seconds":5,"aspect_ratio":"16:9","images":["https://cdn.example.com/foo.png?ticket=other"]}`)
	_, differing, err := prepareGeneration(request)
	if err != nil || differing.RequestFingerprint == intent.RequestFingerprint {
		t.Fatalf("source not bound to idempotency: %#v %v", differing, err)
	}
}

func TestRawVideoRejectsInternalCount(t *testing.T) {
	for _, input := range []string{
		`{"model":"video","count":4}`, `{"model":"video","count":4,"seconds":4}`,
		`{"model":"video","count":null}`,
	} {
		_, err := (*Service)(nil).SubmitRawMedia(t.Context(), RawMediaRequest{
			UserID: testUser, KeyID: testKey, Protocol: RawVideo, Body: json.RawMessage(input),
		})
		if err == nil {
			t.Errorf("accepted internal pricing field: %s", input)
		}
	}
}

func TestRawVideoSeparatesAudioSwitchFromReferenceAndBindsBooleanDefault(t *testing.T) {
	body := rawMediaObject(t, `{"audio":false,"audio_url":"https://cdn.example.com/track.wav","quality":"high","reference_mode":"element"}`)
	if err := validateVideoSettings(body); err != nil {
		t.Fatal(err)
	}
	if !rawMediaNonQuoteField(RawVideo, "audio_url") || rawMediaNonQuoteField(RawVideo, "audio") {
		t.Fatal("audio switch and source must remain separate")
	}
	if err := validateVideoSettings(rawMediaObject(t, `{"audio":"https://cdn.example.com/track.wav"}`)); err == nil {
		t.Fatal("scalar audio source bypassed typed slot")
	}
	params, err := normalizeRawMediaQuoteParameters("video_generation", []byte(`{"quality":"high","reference_mode":"element"}`), map[string]pricing.ParameterSpec{
		"quality": {Values: []string{"high"}}, "reference_mode": {Values: []string{"element"}}, "audio": {Boolean: true, Default: "false"},
	}, true)
	if err != nil || string(params) != `{"audio":false,"quality":"high","reference_mode":"element"}` {
		t.Fatalf("params=%s err=%v", params, err)
	}
}

func TestRawVideoBindsConfiguredAliasesWithoutTreatingAudioAsMaterial(t *testing.T) {
	data := configuredProbePNG(t)
	contract := dispatchContract{VideoDurationAs: "duration", RawVideoSources: map[string]int{"style_references": 2},
		PlatformVideoUploads: map[string]models.VideoUploadInput{"style_references": {
			Name: "style_references", MaxCount: 2, MaxBytes: 1024, MIMETypes: []string{"image/png"},
		}},
	}
	req := SubmitRequest{rawMedia: RawVideo, videoFiles: []upstreammedia.VideoUpload{{Field: "style_references", ContentType: "image/png", Data: data}}}
	params := json.RawMessage(`{"audio":false,"count":11,"quality":"custom","reference_mode":"style"}`)
	body := rawMediaObject(t, `{"prompt":"fixture","seconds":11}`)
	if err := bindRawMediaContract(t.Context(), req, body, params, contract); err != nil {
		t.Fatal(err)
	}
	if body["seconds"] != nil || body["style_references"] != nil || string(body["duration"]) != "11" || string(body["audio"]) != "false" || string(body["quality"]) != `"custom"` || string(body["reference_mode"]) != `"style"` || req.videoFiles[0].Field != "style_references" {
		t.Fatalf("wrong outbound parameter shape: %s / %q", body, req.videoFiles[0].Field)
	}
	req.videoFiles[0].Field = "element_references"
	if err := bindRawMediaContract(t.Context(), req, body, params, contract); !errors.Is(err, ErrStoreInput) {
		t.Fatalf("unconfigured source accepted: %v", err)
	}
}

func TestVideoDispatchUsesExplicitPresenceRules(t *testing.T) {
	rules := []models.VideoPresenceRule{
		{Type: "requires", Fields: [2]string{"end_frame", "start_frame"}},
		{Type: "exclusive", Fields: [2]string{"audio", "audio_url"}},
		{Type: "requires", Fields: [2]string{"start_frame", "count"}},
	}
	for _, tc := range []struct {
		body  string
		files []upstreammedia.VideoUpload
		ok    bool
	}{
		{`{"duration":7}`, []upstreammedia.VideoUpload{{Field: "start_frame"}, {Field: "end_frame"}}, true},
		{`{"seconds":7}`, []upstreammedia.VideoUpload{{Field: "end_frame"}}, false},
		{`{"audio":false}`, []upstreammedia.VideoUpload{{Field: "audio_url"}}, false},
		{`{"audio":false}`, nil, true},
		{`{"audio":null}`, []upstreammedia.VideoUpload{{Field: "audio_url"}}, true},
	} {
		if err := validateVideoPresenceRules(rawMediaObject(t, tc.body), tc.files, rules); (err == nil) != tc.ok {
			t.Errorf("body %s: %v", tc.body, err)
		}
	}
}

func TestRawVideoFrozenSourceLimitsAndExternalURL(t *testing.T) {
	contract := dispatchContract{VideoReferenceImage: true, VideoImageField: "images"}
	valid := rawMediaObject(t, `{"image":"https://cdn.example.com/ref.jpg?sig=a%2Bb"}`)
	if err := validateRawVideoSources(valid, contract); err != nil || string(valid["images"]) != `["https://cdn.example.com/ref.jpg?sig=a%2Bb"]` || valid["image"] != nil {
		t.Fatalf("valid external source was rejected or changed: %#v %v", valid, err)
	}
	for _, raw := range []string{
		`{"image":"https://127.0.0.1/ref.jpg"}`,
		`{"image":"https://cdn.example.com@metadata.google.internal/ref.jpg"}`,
		`{"image":"file:///etc/passwd"}`,
		`{"image":"https://cdn.example.com:8443/ref.jpg"}`,
		`{"image":"https://cdn.example.com/ref.jpg#"}`,
		`{"image":"https://cdn.example.com/a.jpg","images":["https://cdn.example.com/b.jpg"]}`,
		`{"videos":["https://cdn.example.com/ref.mp4"]}`,
		`{"images":["https://cdn.example.com/a.jpg","https://cdn.example.com/b.jpg"]}`,
	} {
		if err := validateRawVideoSources(rawMediaObject(t, raw), contract); err == nil {
			t.Fatalf("unexpected acceptance of %s", raw)
		}
	}
	contract.RawVideoSources = map[string]int{"videos": 1, "images": 2}
	if err := validateRawVideoSources(rawMediaObject(t, `{"videos":["https://cdn.example.com/ref.mp4"],"images":["https://cdn.example.com/a.jpg","https://cdn.example.com/b.jpg"]}`), contract); err != nil {
		t.Fatalf("frozen mixed references: %v", err)
	}
	if err := checkRawSourceDNS(t.Context(), valid, func(_ context.Context, host string) ([]net.IPAddr, error) {
		if host != "cdn.example.com." {
			t.Fatalf("unexpected DNS host %q", host)
		}
		return []net.IPAddr{{IP: net.ParseIP("8.8.8.8")}}, nil
	}); err != nil {
		t.Fatal(err)
	}
	if err := checkRawSourceDNS(t.Context(), valid, func(context.Context, string) ([]net.IPAddr, error) {
		return []net.IPAddr{{IP: net.ParseIP("8.8.8.8")}, {IP: net.ParseIP("169.254.169.254")}}, nil
	}); !errors.Is(err, ErrStoreInput) {
		t.Fatalf("mixed private/public DNS was not rejected: %v", err)
	}
}

func TestRawMediaAutoQuoteReplayUsesSameKeyAndSourceFingerprint(t *testing.T) {
	for _, mismatch := range []bool{false, true} {
		req := PostpayRequest{ReserveRequest: storeRequest(), Capability: "video_generation", ModelID: "video", Endpoint: "video_generation", autoQuote: true, rawMedia: true}
		req.KeyID, req.QuoteID = testKey, ""
		oldKey := testKey
		if mismatch {
			oldKey = testOffering
		}
		steps := []storeStep{rowStep("FOR NO KEY UPDATE", true), rowStep("COALESCE(j.quote_id", testJob, "", testCall,
			req.RequestFingerprint, testQuote, oldKey, false)}
		tx := &storeTx{t: t, steps: steps}
		got, err := (Store{}).AdmitPostpayTx(t.Context(), tx, req)
		if len(tx.steps) != 0 || mismatch && !errors.Is(err, ErrStoreConflict) || !mismatch && (err != nil || !got.Replayed || got.JobID != testJob) {
			t.Fatalf("mismatch=%v got=%#v err=%v remaining=%d", mismatch, got, err, len(tx.steps))
		}
	}
}

func TestRawMediaCreatesKeyBoundQuoteAndWalletHold(t *testing.T) {
	now := time.Now().UTC()
	const maximum = "2.000000"
	const params = `{"n":1}`
	rule := []byte(`{"unit":"request","per_request":"2"}`)
	constraints := []byte(`{"quote_contract":{"fixed_maximum":1,"platform_maximum":1,"parameters":{"n":{"minimum":1,"maximum":1}}}}`)
	contract := pricing.Contract{ID: testActivation, Configured: true, Unit: pricing.Request,
		FixedMaximum: 1, PlatformMaximum: 1, ReviewMaxPoints: maximum, AllowedParameters: map[string]pricing.ParameterSpec{"n": {Minimum: 1, Maximum: 1}}}
	price := pricing.Version{ID: testPrice, OfferingID: testOffering, Rule: pricing.Rule{Unit: pricing.Request, PerRequest: "2"}}
	bounds, err := pricing.DeriveBounds(contract, price, []byte(params))
	if err != nil {
		t.Fatal(err)
	}
	req := PostpayRequest{ReserveRequest: storeRequest(), ModelID: "image", Capability: "image_generation", Endpoint: "image_generation", autoQuote: true, rawMedia: true}
	req.QuoteID, req.KeyID = "", testKey
	activation := activationStep(now, req.Capability, req.Endpoint, maximum, constraints, rule)
	var generatedQuoteID string
	quote := storeStep{sql: "INSERT INTO public.quotes", exec: func(args []any) (pgconn.CommandTag, error) {
		generatedQuoteID = args[0].(string)
		if args[1] != testUser || args[3] != testPrice || string(args[4].(json.RawMessage)) != params || args[9] != testKey {
			t.Fatalf("raw auto-quote failed to bind actor and normalized params: %v", args)
		}
		return pgconn.NewCommandTag("INSERT 0 1"), nil
	}}
	lock := rowStep("FROM public.quotes", testOffering, testPrice, maximum, maximum, now.Add(time.Minute), false)
	lock.queryArgs = func(args []any) {
		if generatedQuoteID == "" || args[0] != generatedQuoteID || args[2] != testKey {
			t.Fatalf("auto-quote could not be locked with Key ownership: %v", args)
		}
	}
	keyCheck := rowStep("ELSE COALESCE(q.max_points,r.max_points,ac.max_points", true)
	keyCheck.queryArgs = func(args []any) {
		if args[0] != testKey || args[3] != maximum {
			t.Fatalf("Key quota missing frozen upper bound: %v", args)
		}
	}
	steps := append(initialStoreSteps(), admissionSchemaStep(true, false, true), rowStep("public.model_offerings", testOffering),
		admissionTimeStep(req.KeyID, now), activation,
		activationSchemaStep(true), activation, activationSchemaStep(true), activation,
		quote, writeStep("INSERT INTO public.quote_usage_evidence"), lock,
		activationSchemaStep(true), activation,
		rowStep("e.activation_id=$2::uuid AND e.publication_review_id IS NULL", []byte(`{"requests":1}`), []byte(`{"requests":1}`), []byte(params), bounds.Fingerprint),
		lockKeyForAdmissionStep(), keyCheck, walletFundingStep(t, maximum, maximum), writeStep("UPDATE public.quotes"),
		rowStep("INSERT INTO public.generation_jobs", testJob), rowStep("dispatch_activation_id", testCall))
	steps = append(steps, postpayWalletSteps(maximum)...)
	steps = append(steps, writeStep("UPDATE public.wallets"), writeStep("INSERT INTO public.wallet_ledger"))
	tx := &storeTx{t: t, steps: steps}
	got, err := (Store{}).AdmitPostpayTx(t.Context(), tx, req)
	if err != nil || got.JobID != testJob || string(got.rawParameters) != params || len(tx.steps) != 0 {
		t.Fatalf("got=%#v err=%v remaining=%d", got, err, len(tx.steps))
	}
}

func TestRawGeminiExtractsTypedOptionsForSavedContract(t *testing.T) {
	for _, config := range []string{`"1K"`, `"2K"`, `true`} {
		payload := `{"contents":[{"role":"user","parts":[{"text":"image"}]}],"generationConfig":{"responseModalities":["TEXT","IMAGE"],"imageConfig":{"imageSize":` + config + `,"aspectRatio":"1:1"}}}`
		mode, body, err := geminiRawMedia(rawMediaObject(t, payload))
		if config == `true` && err == nil || config == `"1K"` && (err != nil || mode != "image_generation" || body["size"] != nil) || config == `"2K"` && (err != nil || string(body["size"]) != config) {
			t.Fatalf("config %s: %s %#v %v", config, mode, body, err)
		}
	}
}

func TestGeminiResolutionUsesSingleNativeSizeField(t *testing.T) {
	body := rawMediaObject(t, `{"prompt":"fixture","resolution":"2K","aspect_ratio":"16:9"}`)
	payload, err := configuredGeminiImagePayload(body, nil)
	if err != nil {
		t.Fatal(err)
	}
	fields := rawMediaObject(t, string(payload))
	config := rawMediaObject(t, string(fields["generationConfig"]))
	wire := rawMediaObject(t, string(config["imageConfig"]))
	if string(wire["imageSize"]) != `"2K"` || string(wire["aspectRatio"]) != `"16:9"` || len(wire) != 2 {
		t.Fatal(string(payload))
	}
	body["size"] = json.RawMessage(`"1K"`)
	if _, err := configuredGeminiImagePayload(body, nil); !errors.Is(err, ErrStoreInput) {
		t.Fatalf("conflicting size aliases accepted: %v", err)
	}
}

func TestLegacyGeminiSquareUsesNative1KTier(t *testing.T) {
	contract := dispatchContract{ImageWireProtocol: "gemini_generate_content"}
	for _, size := range []string{"1K", "1024x1024"} {
		input := rawMediaObject(t, `{"contents":[{"role":"user","parts":[{"text":"image"}]}],"generationConfig":{"responseModalities":["TEXT","IMAGE"],"imageConfig":{"imageSize":"`+size+`","aspectRatio":"1:1"}}}`)
		_, body, err := geminiRawMedia(input)
		if err != nil {
			t.Fatal(err)
		}
		err = bindRawMediaContract(t.Context(), SubmitRequest{rawMedia: RawGeminiImage}, body, []byte(`{"resolution":"1024x1024"}`), contract)
		if (err == nil) != (size == "1K") || body["resolution"] != nil {
			t.Fatalf("size %s: body %s, error %v", size, body["resolution"], err)
		}
	}
}

func TestRawGeminiPreservesNativeImageOptionsAndBindsFingerprint(t *testing.T) {
	const input = `{"contents":[{"role":"user","parts":[{"text":"image"}]}],"generationConfig":{"responseModalities":["IMAGE","TEXT"],"imageConfig":{"imageSize":"1K","aspectRatio":"1:1","outputMimeType":"image/png"},"temperature":0.8},"safetySettings":[{"category":"HARM_CATEGORY_HARASSMENT","threshold":"BLOCK_ONLY_HIGH"}]}`
	mode, body, err := geminiRawMedia(rawMediaObject(t, input))
	if err != nil || mode != "image_generation" || string(body["prompt"]) != `"image"` {
		t.Fatalf("native extensions rejected: %s %v", mode, err)
	}
	output, err := nativeGeminiImagePayload(json.RawMessage(input), json.RawMessage(`"composed"`))
	if err != nil {
		t.Fatal(err)
	}
	fields := rawMediaObject(t, string(output))
	if string(fields["contents"]) != `[{"parts":[{"text":"composed"}],"role":"user"}]` || string(fields["generationConfig"]) != string(rawMediaObject(t, input)["generationConfig"]) || fields["safetySettings"] == nil {
		t.Fatalf("native settings lost: %s", output)
	}
	req := SubmitRequest{Capability: mode, Body: []byte(`{"prompt":"image"}`), rawMedia: RawGeminiImage, rawGeminiImageBody: []byte(input)}
	_, a, err := prepareGeneration(req)
	if err != nil {
		t.Fatal(err)
	}
	req.rawGeminiImageBody = output
	_, b, err := prepareGeneration(req)
	if err != nil || a.RequestFingerprint == b.RequestFingerprint || string(b.RequestParameters) != `{}` {
		t.Fatalf("native settings must affect only the dispatch fingerprint: %v", err)
	}
}

func TestRawMediaQuoteProjectsConfiguredFieldsAndRejectsUnsafeExtensions(t *testing.T) {
	params := map[string]pricing.ParameterSpec{"quality": {Values: []string{"high"}}}
	const safe = `{"quality":"high","background":"transparent","options":{"seed":7,"effects":["soft",true]}}`
	for _, capability := range []string{"image_generation", "image_edit", "video_generation"} {
		out, err := normalizeRawMediaQuoteParameters(capability, []byte(safe), params, true)
		if err != nil || string(out) != `{"quality":"high"}` {
			t.Fatalf("%s quote must not include extensions: %s %v", capability, out, err)
		}
	}
	for _, raw := range []string{
		`{"options":{"uri":"secret"}}`, `{"options":{"seed":"https://localhost/a"}}`,
		`{"options":{"seed":"/tmp/image.png"}}`, `{"options":{"fileData":{"opaque":true}}}`,
		`{"options":{"seed":1,"seed":2}}`, `{"n":2}`, `{"numOutputs":2}`, `{"options":{"candidateCount":3}}`, `{"QUALITY":"low"}`,
	} {
		if _, err := normalizeRawMediaQuoteParameters("image_generation", []byte(raw), params, true); !errors.Is(err, ErrStoreInput) {
			t.Errorf("unsafe extension %s passed: %v", raw, err)
		}
	}
	for _, extension := range []string{`"candidateCount":2`, `"options":{"fileUri":"https://private.example/file"}`, `"image_size":"2K"`} {
		const prefix = `{"contents":[{"role":"user","parts":[{"text":"image"}]}],"generationConfig":{"responseModalities":["TEXT","IMAGE"],"imageConfig":{"imageSize":"1K","aspectRatio":"1:1"},`
		if _, _, err := geminiRawMedia(rawMediaObject(t, prefix+extension+`}}`)); !errors.Is(err, ErrStoreInput) {
			t.Errorf("unsafe Gemini options %s passed: %v", extension, err)
		}
	}
}

func TestRawMediaDispatchRetainsNativeExtensionsAndRejectsUnmappedConversions(t *testing.T) {
	const image = `{"prompt":"draw","background":"transparent"}`
	for _, protocol := range []RawMediaProtocol{RawImageGeneration, RawImageEdit} {
		body := rawMediaObject(t, image)
		req := SubmitRequest{rawMedia: protocol}
		if err := bindRawMediaContract(t.Context(), req, body, []byte(`{"n":1}`), dispatchContract{}); err != nil || string(body["background"]) != `"transparent"` {
			t.Fatalf("image field was not retained for %s: %v", protocol, err)
		}
		if protocol == RawImageEdit {
			if err := bindRawMediaContract(t.Context(), req, body, []byte(`{"n":1}`), dispatchContract{MediaInputTransport: "url"}); !errors.Is(err, ErrStoreInput) {
				t.Fatalf("image form converted unchecked: %v", err)
			}
		}
	}
	const video = `{"prompt":"move","seconds":7,"motion_strength":"0.8"}`
	req := SubmitRequest{rawMedia: RawVideo, rawVideoFormExtensions: true}
	contract := dispatchContract{VideoDurationAs: "duration", PlatformVideoPrompt: "required"}
	body := rawMediaObject(t, video)
	if err := bindRawMediaContract(t.Context(), req, body, []byte(`{}`), contract); err != nil || body["seconds"] != nil || string(body["duration"]) != `7` || string(body["motion_strength"]) != `"0.8"` {
		t.Fatalf("video settings lost or duration misbound: %#v %v", body, err)
	}
	contract.MediaInputTransport = "url"
	if err := bindRawMediaContract(t.Context(), req, rawMediaObject(t, video), []byte(`{}`), contract); !errors.Is(err, ErrStoreInput) {
		t.Fatalf("video form converted unchecked: %v", err)
	}
	req.rawVideoFormExtensions = false // Native JSON remains expressible.
	if err := bindRawMediaContract(t.Context(), req, rawMediaObject(t, video), []byte(`{}`), contract); err != nil {
		t.Fatalf("native JSON extension rejected: %v", err)
	}
}

type rawMediaMockDB struct{ tx pgx.Tx }

func (db rawMediaMockDB) Begin(context.Context) (pgx.Tx, error) { return db.tx, nil }

type rawMediaLookupTx struct{ *storeTx }

func (rawMediaLookupTx) Rollback(context.Context) error { return nil }

func TestRawMediaDirectDownloadRejectsUnverifiedResult(t *testing.T) {
	lookup := rowStep("j.api_key_id=NULLIF", testCall, "video_generation", "upstream-model", "settlement_pending", "req-id", "task-id", "scope",
		json.RawMessage(nil), json.RawMessage(nil), json.RawMessage(`{"count":5}`), json.RawMessage(nil), []byte(nil), "0", "0", false, true, true, false, (*xiaoxiaoStatementTerms)(nil), false, json.RawMessage(nil), json.RawMessage(nil))
	lookup.queryArgs = func(args []any) {
		if len(args) != 3 || args[0] != testJob || args[1] != testUser || args[2] != testKey {
			t.Fatalf("missing owner and originating Key in content lookup: %v", args)
		}
	}
	tx := &storeTx{t: t, steps: []storeStep{rowStep("WHERE child_job_id=$1", false), lookup}}
	s := Service{DB: rawMediaMockDB{tx: rawMediaLookupTx{tx}}}
	if _, _, err := s.RawMediaContent(t.Context(), testUser, testKey, testJob, RawVideo); !errors.Is(err, jobs.ErrNotFound) || len(tx.steps) != 0 {
		t.Fatalf("unverified content was not rejected: %v", err)
	}
}
