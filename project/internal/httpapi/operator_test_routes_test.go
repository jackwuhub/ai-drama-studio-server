package httpapi

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"log/slog"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"net/url"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"ai-drama-studio-server/internal/auth"
	"ai-drama-studio-server/internal/generation"
	"ai-drama-studio-server/internal/models"
	"ai-drama-studio-server/internal/modeltemplate"
	"ai-drama-studio-server/internal/operatortest"
	"ai-drama-studio-server/internal/tempassets"
	"github.com/gin-gonic/gin"
)

func TestOperatorMediaURLIsScopedAndExpiresWithPreview(t *testing.T) {
	const operator = "11111111-1111-4111-8111-111111111111"
	runner := &configuredHTTPProbe{run: make(chan struct{}), plan: func(_, _, mode string, _ generation.ConfiguredProbeInput) (generation.OperatorProbePlan, error) {
		return generation.OperatorProbePlan{Mode: mode}, nil
	}, report: func(update func(generation.OperatorProbeUpdate)) {
		update(generation.OperatorProbeUpdate{Stage: "succeeded", MIME: "video/mp4", Media: []byte("fixture-video")})
	}}
	service, err := operatortest.New(filepath.Join(t.TempDir(), "journal"), runner)
	if err != nil {
		t.Fatal(err)
	}
	inputs, err := tempassets.New(tempassets.Config{Dir: filepath.Join(t.TempDir(), "assets"), PublicOrigin: "https://assets.example.com", Secret: bytes.Repeat([]byte("k"), 32)})
	if err != nil {
		t.Fatal(err)
	}
	store, err := inputs.NewResultStore()
	if err != nil {
		t.Fatal(err)
	}
	receipt, err := service.StartConfigured(t.Context(), operator, "key", "model", "video_generation", generation.ConfiguredProbeInput{TemplateVersion: 1, Parameters: map[string]json.RawMessage{}})
	if err != nil {
		t.Fatal(err)
	}
	<-runner.run
	owner := operator
	router := gin.New()
	registerOperatorTestRoutes(router.Group("/admin", func(c *gin.Context) { c.Set(principalKey, auth.Principal{Domain: auth.Operator, ID: owner}) }), service, store)
	path := "/admin/model-tests/" + receipt.ID + "/url"
	rec := httptest.NewRecorder()
	router.ServeHTTP(rec, httptest.NewRequest("GET", path, nil))
	var body struct {
		URL string `json:"url"`
	}
	if rec.Code != 200 || json.Unmarshal(rec.Body.Bytes(), &body) != nil {
		t.Fatalf("preview URL: %d %s", rec.Code, rec.Body)
	}
	data, mime, err := store.ReadResult(body.URL)
	if err != nil || mime != "video/mp4" || string(data) != "fixture-video" {
		t.Fatal("invalid hosted preview", err)
	}
	u, _ := url.Parse(body.URL)
	if u == nil || u.Query().Get("expires") == "" {
		t.Fatal("unsigned preview")
	}
	owner = "22222222-2222-4222-8222-222222222222"
	rec = httptest.NewRecorder()
	router.ServeHTTP(rec, httptest.NewRequest("GET", path, nil))
	if rec.Code != 404 {
		t.Fatalf("cross-operator access: %d", rec.Code)
	}
	rec = httptest.NewRecorder()
	router.ServeHTTP(rec, httptest.NewRequest("GET", "/admin/model-tests/"+receipt.ID+"/content", nil))
	if rec.Code != 404 {
		t.Fatal("old content endpoint remains available")
	}
}

func TestOperatorModelTestsRequireOperatorSession(t *testing.T) {
	service, err := operatortest.New(filepath.Join(t.TempDir(), "journal"), &generation.Service{})
	if err != nil {
		t.Fatal(err)
	}
	router := NewBusinessRouter(slog.Default(), nil, &auth.Service{}, BusinessServices{OperatorTests: service})
	for _, tc := range []struct{ method, path string }{
		{"POST", "/api/v1/admin/model-tests"}, {"GET", "/api/v1/admin/model-tests/options?model_id=x"},
		{"GET", "/api/v1/admin/model-tests/skill-options?mode=text_chat"},
		{"GET", "/api/v1/admin/model-tests/options?model_id=x&price_version_id=11111111-1111-4111-8111-111111111111"},
		{"GET", "/api/v1/admin/model-tests?attempt_key=same"}, {"GET", "/api/v1/admin/model-tests/xyz/url"},
	} {
		req := httptest.NewRequest(tc.method, tc.path, strings.NewReader(`{"model_id":"x","mode":"text","price_version_id":"11111111-1111-4111-8111-111111111111"}`))
		req.Header.Set("X-Validation-User-Session", "a-user-token")
		res := httptest.NewRecorder()
		router.ServeHTTP(res, req)
		if res.Code != http.StatusUnauthorized {
			t.Fatalf("%s got %d", tc.path, res.Code)
		}
	}
}

func TestOperatorModelTestSkillOnlyAcceptsExplicitIdentifiers(t *testing.T) {
	const prefix = `{"model_id":"x","mode":"text_chat","template_version":2,"parameters":{},"skill":`
	for _, raw := range []string{`null`, `{}`, `{"stage":"outline","stage":"script"}`, `{"stage":"outline","body":"private"}`,
		`{"stage":"outline","option_ids":null}`, `{"stage":"outline","option_ids":[null]}`, `{"stage":"outline","option_ids":["x","y","z","q","w"]}`} {
		if _, err := decodeOperatorTestRequest([]byte(prefix + raw + `}`)); err != generation.ErrOperatorProbeSkill {
			t.Fatalf("malformed Skill accepted: %s (%v)", raw, err)
		}
	}
	got, err := decodeOperatorTestRequest([]byte(prefix + `{"stage":"script","source_mode":"script","option_ids":["story.wuxia"]}}`))
	if err != nil || got.input.Skill == nil || got.input.Skill.Stage != "script" || got.input.Skill.SourceMode != "script" || len(got.input.Skill.OptionIDs) != 1 {
		t.Fatalf("valid selection not forwarded: %+v %v", got, err)
	}
}

func TestOperatorModelTestsRejectExplicitPriceBeforePlanning(t *testing.T) {
	const price = "11111111-1111-4111-8111-111111111111"
	const bodyPrefix = `{"model_id":"x","mode":"text_chat","template_version":2,"parameters":{}`
	router := operatorProbeRouter(t, &configuredHTTPProbe{plan: func(_, _, _ string, _ generation.ConfiguredProbeInput) (generation.OperatorProbePlan, error) {
		t.Fatal("explicit legacy pricing input reached planner")
		return generation.OperatorProbePlan{}, nil
	}})
	for _, tc := range []struct{ method, suffix, body, part string }{
		{"GET", "/options?model_id=x&price_version_id=", "", ""},
		{"GET", "/options?model_id=x&price_version_id=" + price, "", ""},
		{"GET", "/options?model_id=x&price%5Fversion%5Fid=" + price, "", ""},
		{"GET", "/options?model_id=x&price_version_id=" + price + "&price_version_id=" + price, "", ""},
		{"POST", "?price_version_id=" + price, bodyPrefix + `}`, ""},
		{"POST", "", bodyPrefix + `,"price_version_id":"` + price + `"}`, ""},
		{"POST", "", bodyPrefix + `,"price_version_id":null}`, ""},
		{"POST", "", bodyPrefix + `,"price_version_id":""}`, ""},
		{"POST", "", bodyPrefix + `}`, "price_version_id"},
	} {
		path := "/admin/model-tests" + tc.suffix
		req := httptest.NewRequest(tc.method, path, nil)
		if tc.method == "POST" {
			req = operatorMultipartRequest(t, path, func(w *multipart.Writer) {
				writeOperatorRequestField(t, w, tc.body)
				if tc.part != "" {
					if err := w.WriteField(tc.part, price); err != nil {
						t.Fatal(err)
					}
				}
			})
		}
		req.Header.Set("Idempotency-Key", "explicit-price")
		res := httptest.NewRecorder()
		router.ServeHTTP(res, req)
		if res.Code != http.StatusConflict || !strings.Contains(res.Body.String(), "MODEL_TEST_PRICE_UNAVAILABLE") {
			t.Fatalf("explicit price must not become a connectivity probe: %d %s", res.Code, res.Body.String())
		}
	}
	res := httptest.NewRecorder()
	router.ServeHTTP(res, httptest.NewRequest(http.MethodGet, "/admin/model-tests/options?model_id=x&price_version_id=%ZZ", nil))
	if res.Code != http.StatusUnprocessableEntity || !strings.Contains(res.Body.String(), "MODEL_TEST_INPUT_INVALID") {
		t.Fatalf("malformed query must fail closed: %d %s", res.Code, res.Body.String())
	}
}

func operatorMultipartRequest(t *testing.T, path string, fill func(*multipart.Writer)) *http.Request {
	t.Helper()
	var body bytes.Buffer
	w := multipart.NewWriter(&body)
	fill(w)
	if err := w.Close(); err != nil {
		t.Fatal(err)
	}
	req := httptest.NewRequest(http.MethodPost, path, &body)
	req.Header.Set("Content-Type", w.FormDataContentType())
	req.Header.Set("Idempotency-Key", "operator-test")
	return req
}

func writeOperatorRequestField(t *testing.T, w *multipart.Writer, payload string) {
	t.Helper()
	if err := w.WriteField("request", payload); err != nil {
		t.Fatal(err)
	}
}

type configuredHTTPProbe struct {
	options func(model, price string) (generation.ConfiguredProbeOptions, error)
	plan    func(model, price, mode string, in generation.ConfiguredProbeInput) (generation.OperatorProbePlan, error)
	bind    func(id string) error
	run     chan struct{}
	report  func(func(generation.OperatorProbeUpdate))
}

func (r *configuredHTTPProbe) ConfiguredProbeOptions(_ context.Context, model, price string) (generation.ConfiguredProbeOptions, error) {
	return r.options(model, price)
}

func (r *configuredHTTPProbe) PlanConfiguredProbe(_ context.Context, model, price, mode string, in generation.ConfiguredProbeInput) (generation.OperatorProbePlan, error) {
	return r.plan(model, price, mode, in)
}

func (r *configuredHTTPProbe) BindConfiguredProbeReceipt(_ context.Context, _ generation.OperatorProbePlan, _, id string) error {
	if r.bind != nil {
		return r.bind(id)
	}
	return nil
}

func (r *configuredHTTPProbe) RunOperatorProbe(_ context.Context, _ generation.OperatorProbePlan, update func(generation.OperatorProbeUpdate)) {
	if r.report != nil {
		r.report(update)
	} else {
		update(generation.OperatorProbeUpdate{Stage: "succeeded"})
	}
	close(r.run)
}

func operatorProbeRouter(t *testing.T, runner operatortest.Runner) *gin.Engine {
	t.Helper()
	service, err := operatortest.New(filepath.Join(t.TempDir(), "journal"), runner)
	if err != nil {
		t.Fatal(err)
	}
	router := gin.New()
	registerOperatorTestRoutes(router.Group("/admin", func(c *gin.Context) {
		c.Set(principalKey, auth.Principal{Domain: auth.Operator, ID: "fixture-operator"})
	}), service)
	return router
}

func TestOperatorTestStatusReturnsProgressAndSafeDiagnostic(t *testing.T) {
	const path = "/admin/model-tests"
	const payload = `{"model_id":"x","mode":"video_generation","template_version":2,"parameters":{}}`
	ready, release := make(chan struct{}), make(chan struct{})
	runner := &configuredHTTPProbe{run: make(chan struct{})}
	runner.plan = func(_, _, mode string, _ generation.ConfiguredProbeInput) (generation.OperatorProbePlan, error) {
		return generation.OperatorProbePlan{Mode: mode}, nil
	}
	runner.report = func(update func(generation.OperatorProbeUpdate)) {
		percent := 0.0
		update(generation.OperatorProbeUpdate{Stage: "running", MediaStage: "queued", ProgressPercent: &percent,
			UpstreamTaskID: "private-task", UpstreamRequestID: "private-request"})
		close(ready)
		select {
		case <-release:
		case <-time.After(3 * time.Second):
			t.Error("test did not release the operator runner")
		}
		update(generation.OperatorProbeUpdate{Stage: "failed", Message: "上游报告生成失败。", BillingStatus: "unavailable",
			Diagnostic: &generation.OperatorProbeDiagnostic{Code: "UPSTREAM_TASK_FAILED", UpstreamCode: "insufficient_quota"}})
	}
	router := operatorProbeRouter(t, runner)
	res := httptest.NewRecorder()
	router.ServeHTTP(res, operatorMultipartRequest(t, path, func(w *multipart.Writer) { writeOperatorRequestField(t, w, payload) }))
	var started operatortest.Receipt
	if res.Code != http.StatusAccepted || json.Unmarshal(res.Body.Bytes(), &started) != nil || started.ID == "" {
		t.Fatalf("test not started: %d %s", res.Code, res.Body.String())
	}
	select {
	case <-ready:
	case <-time.After(3 * time.Second):
		t.Fatal("progress was not checkpointed")
	}
	get := func(suffix string) operatortest.Receipt {
		res := httptest.NewRecorder()
		router.ServeHTTP(res, httptest.NewRequest(http.MethodGet, path+suffix, nil))
		var result operatortest.Receipt
		if res.Code != http.StatusOK || strings.Contains(res.Body.String(), "private-") || json.Unmarshal(res.Body.Bytes(), &result) != nil {
			t.Fatalf("invalid status response: %d %s", res.Code, res.Body.String())
		}
		return result
	}
	active := get("/" + started.ID)
	close(release)
	if active.Status != "running" || active.MediaStage != "queued" || active.ProgressPercent == nil || *active.ProgressPercent != 0 {
		t.Fatalf("missing zero progress: %+v", active)
	}
	select {
	case <-runner.run:
	case <-time.After(3 * time.Second):
		t.Fatal("diagnostic was not checkpointed")
	}
	failed := get("?attempt_key=operator-test")
	if failed.Status != "failed" || failed.Diagnostic == nil || failed.Diagnostic.UpstreamCode != "insufficient_quota" || failed.ProgressPercent != nil {
		t.Fatalf("missing terminal diagnostic: %+v", failed)
	}
}

func TestOperatorModelTestConfiguredOptionsAndMultipart(t *testing.T) {
	const path = "/admin/model-tests"
	const payload = `{"model_id":"x","mode":"image_edit","template_version":2,"parameters":{"prompt":"test"}}`
	runner := &configuredHTTPProbe{run: make(chan struct{})}
	route := modeltemplate.Route{Method: http.MethodPost, Path: "/v1/images/edits"}
	runner.options = func(model, price string) (generation.ConfiguredProbeOptions, error) {
		if model != "x" || price != "" {
			t.Fatalf("incorrect options request: %q %q", model, price)
		}
		return generation.ConfiguredProbeOptions{Modes: []string{"image_edit"}, TemplateVersion: 2,
			Capabilities: []modeltemplate.Capability{{ID: "image_edit"}}, Routes: map[string]modeltemplate.Route{"image_edit": route}}, nil
	}
	runner.plan = func(model, price, mode string, in generation.ConfiguredProbeInput) (generation.OperatorProbePlan, error) {
		ordered := in.Files["images"]
		if model != "x" || price != "" || mode != "image_edit" || in.TemplateVersion != 2 || string(in.Parameters["prompt"]) != `"test"` ||
			len(in.Files) != 1 || len(ordered) != 2 || string(ordered[0]) != "first" || string(ordered[1]) != "second" {
			t.Fatalf("incorrect configured request: %q %q %q %+v", model, price, mode, in)
		}
		return generation.OperatorProbePlan{Mode: mode, ReferenceImage: true, Route: &route}, nil
	}
	var boundID string
	runner.bind = func(id string) error {
		boundID = id
		return nil
	}
	router := operatorProbeRouter(t, runner)
	res := httptest.NewRecorder()
	router.ServeHTTP(res, httptest.NewRequest(http.MethodGet, path+"/options?model_id=x", nil))
	var options struct {
		Modes           []string                       `json:"modes"`
		TemplateVersion int64                          `json:"template_version"`
		Capabilities    []modeltemplate.Capability     `json:"capabilities"`
		Routes          map[string]modeltemplate.Route `json:"routes"`
	}
	if res.Code != 200 || json.Unmarshal(res.Body.Bytes(), &options) != nil || options.TemplateVersion != 2 ||
		len(options.Modes) != 1 || options.Modes[0] != "image_edit" || len(options.Capabilities) != 1 || options.Capabilities[0].ID != "image_edit" ||
		len(options.Routes) != 1 || options.Routes["image_edit"] != route || strings.Contains(res.Body.String(), `"price_version_id"`) {
		t.Fatalf("options: %d %s", res.Code, res.Body.String())
	}
	res = httptest.NewRecorder()
	router.ServeHTTP(res, operatorMultipartRequest(t, path, func(w *multipart.Writer) {
		// File ordering is per field; the metadata need not come first.
		for i, data := range []string{"first", "second"} {
			part, err := w.CreateFormFile("images", "untrusted.bin")
			if err != nil {
				t.Fatal(err)
			}
			if _, err := part.Write([]byte(data)); err != nil {
				t.Fatal(err)
			}
			if i == 0 {
				writeOperatorRequestField(t, w, payload)
			}
		}
	}))
	var receipt operatortest.Receipt
	if res.Code != http.StatusAccepted || json.Unmarshal(res.Body.Bytes(), &receipt) != nil || receipt.Mode != "image_edit" || !receipt.Input.Image || receipt.Status != "submitting" || receipt.TemplateVersion != 2 ||
		receipt.ID == "" || receipt.ID != boundID || receipt.Route == nil || *receipt.Route != route || strings.Contains(res.Body.String(), `"price_version_id"`) || strings.Contains(res.Body.String(), `"connectivity_status"`) {
		t.Fatalf("receipt: %d %s", res.Code, res.Body.String())
	}
	select {
	case <-runner.run:
	case <-time.After(time.Second):
		t.Fatal("runner was not dispatched")
	}
	res = httptest.NewRecorder()
	router.ServeHTTP(res, httptest.NewRequest(http.MethodGet, path+"?attempt_key=operator-test", nil))
	var finished operatortest.Receipt
	if res.Code != http.StatusOK || res.Header().Get("Cache-Control") != "private, no-store" ||
		json.Unmarshal(res.Body.Bytes(), &finished) != nil || finished.ID != receipt.ID || finished.Status != "succeeded" ||
		finished.Route == nil || *finished.Route != route || strings.Contains(res.Body.String(), `"price_version_id"`) || strings.Contains(res.Body.String(), `"connectivity_status"`) {
		t.Fatalf("finished receipt: %d %s", res.Code, res.Body.String())
	}
	res = httptest.NewRecorder()
	router.ServeHTTP(res, httptest.NewRequest(http.MethodGet, path+"/"+receipt.ID, nil))
	if res.Code != http.StatusOK || res.Header().Get("Cache-Control") != "private, no-store" {
		t.Fatalf("status receipt: %d %s", res.Code, res.Body.String())
	}
}

func TestOperatorTextModelTestBindsStreamToReceiptAndIdempotency(t *testing.T) {
	const path = "/admin/model-tests"
	var plans int
	runner := &configuredHTTPProbe{run: make(chan struct{}), plan: func(_, _, mode string, in generation.ConfiguredProbeInput) (generation.OperatorProbePlan, error) {
		plans++
		if mode != "text_chat" || in.Stream == nil || *in.Stream || string(in.Parameters["prompt"]) != `"test"` {
			t.Fatalf("wrong planner input: %s %+v", mode, in)
		}
		return generation.OperatorProbePlan{Mode: mode}, nil
	}}
	router := operatorProbeRouter(t, runner)
	submit := func(stream string) *httptest.ResponseRecorder {
		t.Helper()
		res := httptest.NewRecorder()
		router.ServeHTTP(res, operatorMultipartRequest(t, path, func(w *multipart.Writer) {
			writeOperatorRequestField(t, w, `{"model_id":"x","mode":"text_chat","template_version":2,"parameters":{"prompt":"test"}`+stream+`}`)
		}))
		return res
	}
	first := submit(`,"stream":false`)
	var receipt operatortest.Receipt
	if first.Code != http.StatusAccepted || json.Unmarshal(first.Body.Bytes(), &receipt) != nil || receipt.Stream == nil || *receipt.Stream {
		t.Fatalf("incorrect non-streaming receipt: %d %s", first.Code, first.Body.String())
	}
	for _, stream := range []string{``, `,"stream":true`} {
		if conflict := submit(stream); conflict.Code != http.StatusConflict {
			t.Fatalf("stream change did not conflict: %d %s", conflict.Code, conflict.Body.String())
		}
	}
	if replay := submit(`,"stream":false`); replay.Code != http.StatusAccepted || !strings.Contains(replay.Body.String(), `"stream":false`) || plans != 1 {
		t.Fatalf("non-streaming request replayed or changed: %d %s", replay.Code, replay.Body.String())
	}
	select {
	case <-runner.run:
	case <-time.After(time.Second):
		t.Fatal("runner was not dispatched")
	}
}

func TestOperatorCandidateModelTestBindsChannelAndDraftToReceipt(t *testing.T) {
	const path = "/admin/model-tests"
	const model = "vendor/test-model"
	var plans int
	runner := &configuredHTTPProbe{run: make(chan struct{}), plan: func(id, price, mode string, in generation.ConfiguredProbeInput) (generation.OperatorProbePlan, error) {
		plans++
		if id != model || price != "" || in.CandidateChannel != "sandbox" || in.Template == nil || in.Template.ModelID != model || in.TemplateVersion != 0 {
			t.Fatalf("wrong candidate request: %s %s %+v", id, price, in)
		}
		return generation.OperatorProbePlan{Mode: mode}, nil
	}}
	router := operatorProbeRouter(t, runner)
	submit := func(draft string) *httptest.ResponseRecorder {
		t.Helper()
		res := httptest.NewRecorder()
		router.ServeHTTP(res, operatorMultipartRequest(t, path, func(w *multipart.Writer) { writeOperatorRequestField(t, w, draft) }))
		return res
	}
	const request = `{"candidate_channel":"sandbox","model_id":"` + model + `","mode":"text_chat","template":{"schema_version":1,"model_id":"` + model + `","capabilities":[]},"parameters":{"prompt":"test"}}`
	first := submit(request)
	var receipt operatortest.Receipt
	if first.Code != http.StatusAccepted || json.Unmarshal(first.Body.Bytes(), &receipt) != nil || !receipt.UnsavedConfiguration || receipt.ModelID != model ||
		receipt.Connectivity != "" || receipt.PriceVersionID != "" || strings.Contains(first.Body.String(), `"candidate_channel"`) {
		t.Fatalf("incorrect candidate receipt: %d %s", first.Code, first.Body.String())
	}
	for _, changed := range []string{
		strings.Replace(request, `"sandbox"`, `"aicost"`, 1),
		strings.Replace(request, `"candidate_channel":"sandbox",`, "", 1),
		strings.ReplaceAll(request, model, "vendor/alternate-model"),
		strings.Replace(request, `"schema_version":1`, `"schema_version":2`, 1),
	} {
		if conflict := submit(changed); conflict.Code != http.StatusConflict {
			t.Fatalf("changed candidate did not conflict: %d %s", conflict.Code, conflict.Body.String())
		}
	}
	if replay := submit(request); replay.Code != http.StatusAccepted || !strings.Contains(replay.Body.String(), receipt.ID) || plans != 1 {
		t.Fatalf("candidate replay dispatched or changed: %d %s", replay.Code, replay.Body.String())
	}
	select {
	case <-runner.run:
	case <-time.After(time.Second):
		t.Fatal("mock runner was not dispatched")
	}
}

func TestOperatorCandidateModelTestRejectsInvalidRequestShapes(t *testing.T) {
	const request = `{"candidate_channel":"sandbox","model_id":"x","mode":"text_chat","template":{"schema_version":1,"model_id":"x","capabilities":[]},"parameters":{}}`
	for _, bad := range []string{
		strings.Replace(request, `"sandbox"`, `null`, 1),
		strings.Replace(request, `"sandbox"`, `""`, 1),
		strings.Replace(request, `"candidate_channel":"sandbox",`, `"candidate_channel":"sandbox","candidate_channel":"other",`, 1),
		strings.Replace(request, `"candidate_channel":"sandbox",`, `"candidate_channel":"sandbox","credential_scope":"channel:sandbox",`, 1),
		strings.Replace(request, `"candidate_channel":"sandbox",`, `"candidate_channel":"sandbox","endpoint":"https://example.test/",`, 1),
		strings.Replace(request, `"template":`, `"template_version":2,"template":`, 1),
		strings.Replace(request, `"template":{"schema_version":1,"model_id":"x","capabilities":[]}`, `"template_version":2`, 1),
		strings.Replace(request, `"model_id":"x"`, `"model_id":"not-x"`, 1),
	} {
		if _, err := decodeOperatorTestRequest([]byte(bad)); err != generation.ErrOperatorProbeInput {
			t.Fatalf("bad candidate request accepted or misclassified: %s (%v)", bad, err)
		}
	}
}

func TestOperatorModelTestRejectsMalformedMultipartAndValidationProblems(t *testing.T) {
	const path = "/admin/model-tests"
	const valid = `{"model_id":"x","mode":"text_chat","template_version":2,"parameters":{}}`
	runner := &configuredHTTPProbe{plan: func(_, _, _ string, in generation.ConfiguredProbeInput) (generation.OperatorProbePlan, error) {
		if in.TemplateVersion == 1 {
			return generation.OperatorProbePlan{}, generation.ErrOperatorProbeTemplate
		}
		if len(in.Files["extra"]) > 0 {
			return generation.OperatorProbePlan{}, &modeltemplate.Problem{Field: "extra", Message: "不支持此素材类型"}
		}
		t.Fatal("malformed form reached planner")
		return generation.OperatorProbePlan{}, nil
	}}
	router := operatorProbeRouter(t, runner)
	for _, tc := range []struct {
		name, code, json string
		status           int
		append           func(*multipart.Writer)
	}{
		{"legacy JSON body", "MODEL_TEST_INPUT_INVALID", "", 422, nil},
		{"unknown envelope member", "MODEL_TEST_INPUT_INVALID", strings.Replace(valid, `"mode"`, `"unexpected"`, 1), 422, nil},
		{"duplicate envelope key", "MODEL_TEST_INPUT_INVALID", strings.Replace(valid, `"model_id":"x"`, `"model_id":"x","model_id":"x"`, 1), 422, nil},
		{"duplicate parameter key", "MODEL_TEST_INPUT_INVALID", strings.Replace(valid, `{}`, `{"prompt":"a","prompt":"b"}`, 1), 422, nil},
		{"string stream flag", "MODEL_TEST_INPUT_INVALID", strings.Replace(valid, `"parameters"`, `"stream":"false","parameters"`, 1), 422, nil},
		{"null stream flag", "MODEL_TEST_INPUT_INVALID", strings.Replace(valid, `"parameters"`, `"stream":null,"parameters"`, 1), 422, nil},
		{"duplicate stream flag", "MODEL_TEST_INPUT_INVALID", strings.Replace(valid, `"parameters"`, `"stream":false,"stream":true,"parameters"`, 1), 422, nil},
		{"media stream flag", "MODEL_TEST_INPUT_INVALID", strings.Replace(valid, `"text_chat"`, `"image_generation","stream":false`, 1), 422, nil},
		{"null parameters", "MODEL_TEST_INPUT_INVALID", strings.Replace(valid, `{}`, `null`, 1), 422, nil},
		{"missing version", "MODEL_TEST_TEMPLATE_UNAVAILABLE", strings.Replace(valid, `"template_version":2,`, "", 1), 409, nil},
		{"stale version", "MODEL_TEST_TEMPLATE_UNAVAILABLE", strings.Replace(valid, `"template_version":2`, `"template_version":1`, 1), 409, nil},
		{"repeat request part", "MODEL_TEST_INPUT_INVALID", valid, 422, func(w *multipart.Writer) { writeOperatorRequestField(t, w, valid) }},
		{"extra text form part", "MODEL_TEST_INPUT_INVALID", valid, 422, func(w *multipart.Writer) {
			if err := w.WriteField("other", "extra"); err != nil {
				t.Fatal(err)
			}
		}},
		{"unconfigured file", `"field":"extra"`, valid, 422, func(w *multipart.Writer) {
			p, err := w.CreateFormFile("extra", "other.png")
			if err != nil {
				t.Fatal(err)
			}
			if _, err := p.Write([]byte("source")); err != nil {
				t.Fatal(err)
			}
		}},
		{"oversized metadata", "REQUEST_TOO_LARGE", strings.Repeat(" ", operatorTestMaxRequestBytes) + valid, 413, nil},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var req *http.Request
			if tc.json == "" {
				req = httptest.NewRequest(http.MethodPost, path, strings.NewReader(valid))
				req.Header.Set("Content-Type", "application/json")
				req.Header.Set("Idempotency-Key", "operator-test")
			} else {
				req = operatorMultipartRequest(t, path, func(w *multipart.Writer) {
					writeOperatorRequestField(t, w, tc.json)
					if tc.append != nil {
						tc.append(w)
					}
				})
			}
			res := httptest.NewRecorder()
			router.ServeHTTP(res, req)
			if res.Code != tc.status || !strings.Contains(res.Body.String(), tc.code) {
				t.Fatalf("got %d %s", res.Code, res.Body.String())
			}
		})
	}
}

func TestOperatorModelTestTemplateAndConfigurationStorageErrors(t *testing.T) {
	const path = "/admin/model-tests"
	for _, tc := range []struct {
		method, message string
		status          int
		err             error
	}{
		{http.MethodGet, "MODEL_TEST_TEMPLATE_UNAVAILABLE", http.StatusConflict, generation.ErrOperatorProbeTemplate},
		{http.MethodPost, "MODEL_TEST_STORAGE_UNAVAILABLE", http.StatusServiceUnavailable, models.ErrCatalogStorage},
	} {
		t.Run(tc.method, func(t *testing.T) {
			router := operatorProbeRouter(t, &configuredHTTPProbe{
				options: func(_, _ string) (generation.ConfiguredProbeOptions, error) {
					return generation.ConfiguredProbeOptions{}, tc.err
				},
				plan: func(_, _, _ string, _ generation.ConfiguredProbeInput) (generation.OperatorProbePlan, error) {
					return generation.OperatorProbePlan{}, tc.err
				},
			})
			res := httptest.NewRecorder()
			req := httptest.NewRequest(http.MethodGet, path+"/options?model_id=x", nil)
			if tc.method == http.MethodPost {
				req = operatorMultipartRequest(t, path, func(w *multipart.Writer) {
					writeOperatorRequestField(t, w, `{"model_id":"x","mode":"text_chat","template_version":2,"parameters":{}}`)
				})
			}
			router.ServeHTTP(res, req)
			if res.Code != tc.status || !strings.Contains(res.Body.String(), tc.message) ||
				(tc.method == http.MethodPost && !strings.Contains(res.Body.String(), "模型配置暂不可用")) {
				t.Fatalf("got %d %s", res.Code, res.Body.String())
			}
		})
	}
}

// Emulate a chunked sender; no Content-Length allows early rejection.
type operatorTestZeroReader struct{}

func (operatorTestZeroReader) Read(p []byte) (int, error) { clear(p); return len(p), nil }

func TestOperatorModelTestRejectsOversizedBodyWithMultipartEpilogue(t *testing.T) {
	router := operatorProbeRouter(t, &configuredHTTPProbe{plan: func(_, _, _ string, _ generation.ConfiguredProbeInput) (generation.OperatorProbePlan, error) {
		t.Fatal("oversized request reached planner")
		return generation.OperatorProbePlan{}, nil
	}})
	req := operatorMultipartRequest(t, "/admin/model-tests", func(w *multipart.Writer) {
		writeOperatorRequestField(t, w, `{"model_id":"x","mode":"text_chat","template_version":2,"parameters":{}}`)
	})
	req.Body = io.NopCloser(io.MultiReader(req.Body, io.LimitReader(operatorTestZeroReader{}, operatorTestMaxBodyBytes)))
	req.ContentLength = -1
	res := httptest.NewRecorder()
	router.ServeHTTP(res, req)
	if res.Code != http.StatusRequestEntityTooLarge || !strings.Contains(res.Body.String(), "REQUEST_TOO_LARGE") {
		t.Fatalf("got %d %s", res.Code, res.Body.String())
	}
}

func TestDecodeUnsavedTestConfiguration(t *testing.T) {
	const base = `"model_id":"mdl-local","mode":"text_chat","parameters":{}`
	const spec = `"template":{"schema_version":1,"model_id":"mdl-local","capabilities":[]}`
	in, err := decodeOperatorTestRequest([]byte(`{` + base + `,` + spec + `}`))
	if err != nil || in.input.Template == nil || in.input.TemplateVersion != 0 {
		t.Fatalf("unsaved decode: %+v %v", in, err)
	}
	for _, raw := range []string{
		`{` + base + `,` + spec + `,"template_version":1}`,
		`{` + base + `,"template":{"schema_version":1,"model_id":"another","capabilities":[]}}`,
		`{` + base + `,"template":{"schema_version":1,"model_id":"mdl-local","base_url":"https://example.invalid"}}`,
	} {
		if _, err := decodeOperatorTestRequest([]byte(raw)); err == nil {
			t.Fatalf("accepted %s", raw)
		}
	}
}

func TestUnconfiguredOperatorTestsReturnExplicitServiceError(t *testing.T) {
	router := gin.New()
	registerOperatorTestRoutes(router.Group("/admin"), nil)
	for _, path := range []string{"/admin/model-tests/options?model_id=claude-haiku-5-5", "/admin/model-tests?attempt_key=x", "/admin/model-tests/x", "/admin/model-tests/x/url"} {
		res := httptest.NewRecorder()
		router.ServeHTTP(res, httptest.NewRequest(http.MethodGet, path, nil))
		if res.Code != http.StatusServiceUnavailable || !strings.Contains(res.Body.String(), "MODEL_TEST_STORAGE_UNAVAILABLE") {
			t.Fatalf("%s: %d %s", path, res.Code, res.Body.String())
		}
	}
}
