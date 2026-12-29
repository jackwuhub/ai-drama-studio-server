package generation

import (
	"bytes"
	"context"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"ai-drama-studio-server/internal/aicost"
	"ai-drama-studio-server/internal/aicosttest"
	"ai-drama-studio-server/internal/channelmap"
	"ai-drama-studio-server/internal/jobstate"
	"ai-drama-studio-server/internal/models"
	"ai-drama-studio-server/internal/modeltemplate"
	"ai-drama-studio-server/internal/pricing"
	"ai-drama-studio-server/internal/textstream"
	"ai-drama-studio-server/internal/upstream"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

const (
	aicostTestOwner    = "95900000-0000-4000-8000-000000000001"
	aicostTestKey      = "95900000-0000-4000-8000-000000000002"
	aicostTestOperator = "95900000-0000-4000-8000-000000000003"
	aicostTestMarkup   = "25"
)

type aicostLiveCase struct {
	kind, model, protocol, adapter, capID, path string
	raw                                         RawMediaProtocol
	params                                      map[string]any
	offering                                    string
}

// Only these three fixed paid routes and typed bounded fixtures are possible.
// Each harness invocation admits one case at a time through the platform.
func aicostLiveCases(t *testing.T) []aicostLiveCase {
	t.Helper()
	imageSize := os.Getenv("AICOST_LIVE_IMAGE_SIZE")
	if imageSize == "" {
		imageSize = "1024x1024"
	}
	videoSeconds := os.Getenv("AICOST_LIVE_VIDEO_SECONDS")
	if videoSeconds == "" {
		videoSeconds = "4"
	}
	seconds, err := strconv.Atoi(videoSeconds)
	if err != nil || seconds < 1 || seconds > 5 || !regexp.MustCompile(`^[0-9]{2,4}x[0-9]{2,4}$`).MatchString(imageSize) {
		t.Fatal("invalid bounded image size or video seconds")
	}
	cases := []aicostLiveCase{
		{kind: "text", protocol: "openai_chat", adapter: "openai_chat", capID: "text_chat", path: "/v1/chat/completions",
			params: map[string]any{"stream": false, "max_tokens": 16, "messages": []map[string]string{{"role": "user", "content": "Reply with the single word OK."}}}},
		{kind: "image", protocol: "openai_images", adapter: "openai_image", capID: "image_generation", path: "/v1/images/generations", raw: RawImageGeneration,
			params: map[string]any{"prompt": "A blue circle centered on a plain white background.", "size": imageSize, "n": 1, "quality": "auto", "output_format": "jpeg", "moderation": "auto"}},
		{kind: "video", protocol: "openai_videos", adapter: "aicost_video", capID: "video_generation", path: "/v1/videos", raw: RawVideo,
			params: map[string]any{"prompt": "A simple clay sphere rolls slowly on a plain table, fixed camera.", "seconds": seconds}},
	}
	if size := os.Getenv("AICOST_LIVE_VIDEO_SIZE"); size != "" {
		if !regexp.MustCompile(`^[0-9]{2,4}x[0-9]{2,4}$`).MatchString(size) {
			t.Fatal("invalid video size")
		}
		cases[2].params["size"] = size
	}
	if resolution := os.Getenv("AICOST_LIVE_VIDEO_RESOLUTION"); resolution != "" {
		if resolution != "720p" {
			t.Fatal("video acceptance resolution must be 720p when specified")
		}
		cases[2].params["resolution"] = resolution
	}
	// A video follow-up must not resubmit the already verified text or image.
	switch os.Getenv("AICOST_LIVE_MODALITY") {
	case "":
	case "video":
		cases = cases[2:]
	default:
		t.Fatal("AICOST_LIVE_MODALITY must be empty or video")
	}
	seen := make(map[string]bool)
	for i := range cases {
		c := &cases[i]
		c.model = os.Getenv("AICOST_LIVE_" + strings.ToUpper(c.kind) + "_MODEL")
		if !regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._:/+%-]{0,127}$`).MatchString(c.model) || seen[c.model] {
			t.Fatal("specify distinct, reviewed AICost model IDs for the selected cases")
		}
		seen[c.model] = true
	}
	return cases
}

// Sync both exclusive marker file and directory before allowing a POST. A
// canceled process never automatically retries, even if the outcome is unknown.
func aicostAcceptanceClaim(dir, name string) error {
	f, err := os.OpenFile(filepath.Join(dir, name), os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0600)
	if err != nil {
		return err
	}
	syncErr := f.Sync()
	if err := f.Close(); err != nil || syncErr != nil {
		return errors.Join(err, syncErr)
	}
	d, err := os.Open(dir)
	if err != nil {
		return err
	}
	defer d.Close()
	return d.Sync()
}

type aicostAcceptanceWire struct {
	mode      string
	journal   string
	token     string
	cases     []aicostLiveCase
	active    *aicostLiveCase
	post      int
	status    int
	taskHTTP  int
	taskState string
	ledger    int
	task      int
	fields    map[string]bool
	problems  int
	requestID string
	taskID    string
	headerID  string
}

func (w *aicostAcceptanceWire) wrap(base http.RoundTripper) http.RoundTripper {
	return aicostBillingRoundTrip(func(req *http.Request) (*http.Response, error) {
		// Distinct official clients supply their own transports; the fixture
		// never accepts arbitrary origin, extra paid paths, or media downloads.
		return w.roundTrip(base, req)
	})
}

func (w *aicostAcceptanceWire) roundTrip(base http.RoundTripper, req *http.Request) (*http.Response, error) {
	deny := func() (*http.Response, error) {
		w.problems++
		if req.Body != nil {
			_ = req.Body.Close()
		}
		return nil, errors.New("acceptance transport denied request")
	}
	if req.URL.Scheme != "https" || req.URL.Host != "www.aicost.me" || req.Header.Get("Authorization") != "Bearer "+w.token {
		return deny()
	}
	path := req.URL.Path
	var shape bool
	switch {
	case req.Method == http.MethodGet && path == "/v1/models" && w.active == nil && req.URL.RawQuery == "":
	case req.Method == http.MethodGet && path == "/api/usage/token/logs" && w.active != nil && w.requestID != "" && req.URL.Query().Get("request_id") == w.requestID:
		w.ledger++
	case req.Method == http.MethodGet && w.active != nil && w.active.raw != "" && w.taskID != "" && path == w.active.pathForTask()+w.taskID && req.URL.RawQuery == "":
		w.task++
		shape = true
	case req.Method == http.MethodPost && w.mode != "preflight" && w.active != nil && path == w.active.path && req.URL.RawQuery == "" && w.post == 0:
		if !w.matchPaidBody(req) {
			return deny()
		}
		if w.mode == "live" && aicostAcceptanceClaim(w.journal, w.active.kind+".post-attempted") != nil {
			return deny()
		}
		w.post++
		req.GetBody = nil // never let the HTTP transport replay a paid body
		shape = true
	default:
		return deny()
	}
	var r *http.Response
	var err error
	if w.mode == "offline" {
		r, err = w.synthetic(req)
	} else {
		r, err = base.RoundTrip(req)
	}
	if r != nil && req.Method == http.MethodPost {
		w.status = r.StatusCode
		w.headerID = upstream.CaptureLedgerRequestID(context.Background(), r.Header.Values(upstream.LedgerRequestIDHeader))
	}
	if r != nil && shape {
		onClose := w.captureFields
		if req.Method == http.MethodGet {
			w.taskHTTP = r.StatusCode
			onClose = func(body []byte) {
				w.captureFields(body)
				w.taskState = aicostAcceptanceTaskState(body)
			}
		}
		r.Body = &aicostAcceptanceShape{ReadCloser: r.Body, onClose: onClose}
	}
	return r, err
}

// Store only a fixed category, never a provider message, task ID or URL.
func aicostAcceptanceTaskState(raw []byte) string {
	type status struct {
		Status string `json:"status"`
	}
	var envelope struct {
		status
		Data status `json:"data"`
	}
	if json.Unmarshal(raw, &envelope) != nil {
		return "non_json"
	}
	value := envelope.Status
	if value == "" {
		value = envelope.Data.Status
	}
	switch {
	case completedUpstream(value):
		return "completed"
	case failedUpstream(value):
		return "failed"
	case value != "":
		return "other"
	default:
		return "missing"
	}
}

func TestAICostAcceptanceTaskStateRedactsProviderValues(t *testing.T) {
	for input, want := range map[string]string{
		`{"status":"FAILED","id":"private"}`:             "failed",
		`{"data":{"status":"completed","url":"signed"}}`: "completed",
		`{"status":"arbitrary provider text"}`:           "other",
		`{"id":"private"}`:                               "missing",
		`<html>`:                                         "non_json",
	} {
		if got := aicostAcceptanceTaskState([]byte(input)); got != want {
			t.Fatalf("state %q, want %q", got, want)
		}
	}
}

func (c aicostLiveCase) pathForTask() string {
	if c.raw == RawImageGeneration {
		return "/v1/images/generations/"
	}
	return "/v1/videos/"
}

func (w *aicostAcceptanceWire) matchPaidBody(req *http.Request) bool {
	if req.Body == nil || req.Header.Get("Content-Type") != "application/json" {
		return false
	}
	p, err := io.ReadAll(io.LimitReader(req.Body, 4097))
	_ = req.Body.Close()
	req.Body = io.NopCloser(bytes.NewReader(p))
	var fields map[string]json.RawMessage
	if err != nil || len(p) > 4096 || json.Unmarshal(p, &fields) != nil || len(fields) != len(w.active.params)+1 {
		return false
	}
	model, _ := json.Marshal(w.active.model)
	if !bytes.Equal(fields["model"], model) {
		return false
	}
	for name, wanted := range w.active.params {
		b, _ := json.Marshal(wanted)
		if !bytes.Equal(fields[name], b) {
			return false
		}
	}
	return true
}

type aicostAcceptanceShape struct {
	io.ReadCloser
	buf     bytes.Buffer
	onClose func([]byte)
}

func (r *aicostAcceptanceShape) Read(p []byte) (int, error) {
	n, err := r.ReadCloser.Read(p)
	if r.buf.Len() < 16<<20 {
		r.buf.Write(p[:min(n, (16<<20)-r.buf.Len())])
	}
	return n, err
}

func (r *aicostAcceptanceShape) Close() error {
	r.onClose(r.buf.Bytes())
	return r.ReadCloser.Close()
}

func (w *aicostAcceptanceWire) captureFields(p []byte) {
	var body map[string]json.RawMessage
	if json.Unmarshal(p, &body) != nil {
		return
	}
	for _, name := range []string{"id", "request_id", "task_id", "status", "progress", "choices", "usage", "data", "error", "url", "video_url", "result_url", "duration_seconds", "seconds", "outputs"} {
		if body[name] != nil {
			w.fields[name] = true
		}
	}
	var images []map[string]json.RawMessage
	if json.Unmarshal(body["data"], &images) == nil {
		for _, image := range images {
			for _, field := range []string{"url", "b64_json"} {
				if image[field] != nil {
					w.fields["data[]."+field] = true
				}
			}
		}
	}
}

func (w *aicostAcceptanceWire) synthetic(req *http.Request) (*http.Response, error) {
	defer func() {
		if req.Body != nil {
			_ = req.Body.Close()
		}
	}()
	var body string
	r := &http.Response{StatusCode: http.StatusOK, Header: make(http.Header)}
	r.Header.Set("Content-Type", "application/json")
	path := req.URL.Path
	switch {
	case path == "/v1/models":
		items := make([]map[string]string, 0, len(w.cases))
		for _, c := range w.cases {
			items = append(items, map[string]string{"id": c.model})
		}
		b, _ := json.Marshal(map[string]any{"data": items})
		body = string(b)
	case path == "/api/usage/token/logs":
		request := "fixture-" + w.active.kind
		if req.URL.Query().Get("request_id") != request {
			return nil, errors.New("fixture exact request mismatch")
		}
		body = `{"success":true,"data":{"items":[{"id":1,"type":"consume","quota":40,"amount":0.4,"request_id":` + strconv.Quote(request) + `,"model":` + strconv.Quote(w.active.model) + `}],"currency":"CNY","quota_per_unit":100,"has_more":false}}`
	case path == "/v1/videos/fixture-video-task":
		body = `{"id":"fixture-video-task","status":"completed","progress":100,"duration_seconds":4,"result_url":"https://cdn.example.org/generated.mp4"}`
	case req.Method == http.MethodPost:
		r.Header.Set(upstream.LedgerRequestIDHeader, "fixture-"+w.active.kind)
		switch w.active.kind {
		case "text":
			body = `{"id":"fixture-chat","object":"chat.completion","created":1,"model":` + strconv.Quote(w.active.model) + `,"choices":[{"index":0,"message":{"role":"assistant","content":"OK"},"finish_reason":"stop"}],"usage":{"prompt_tokens":6,"completion_tokens":1,"total_tokens":7}}`
		case "image":
			body = `{"data":[{"url":"https://cdn.example.org/generated.jpeg"}]}`
		case "video":
			body = `{"id":"fixture-video-task","status":"queued","progress":0}`
		}
	}
	if body == "" {
		return nil, errors.New("unexpected synthetic route")
	}
	r.Body = io.NopCloser(strings.NewReader(body))
	return r, nil
}

func TestAICostAcceptanceFixture(t *testing.T) {
	mode := os.Getenv("AICOST_TEST_MODE")
	if mode == "" {
		t.Skip("requires fresh PGlite fixture launcher")
	}
	if mode != "offline" && mode != "preflight" && (mode != "live" || os.Getenv("AICOST_LIVE_ACCEPTANCE") != "1") {
		t.Fatal("invalid AICost acceptance mode or missing live opt-in")
	}
	oldLog := slog.Default()
	slog.SetDefault(slog.New(slog.NewTextHandler(io.Discard, nil))) // Never expose production diagnostic values.
	t.Cleanup(func() { slog.SetDefault(oldLog) })
	ctx, cancel := context.WithTimeout(models.WithAICostRuntime(t.Context()), 13*time.Minute)
	defer cancel()
	pool := aicostAcceptancePool(t, ctx)
	cases := aicostLiveCases(t)
	journal := os.Getenv("AICOST_LIVE_JOURNAL_DIR")
	if mode == "live" {
		info, err := os.Lstat(journal)
		real, realErr := filepath.EvalSymlinks(journal)
		if err != nil || realErr != nil || !filepath.IsAbs(journal) || real != journal || !info.IsDir() || info.Mode().Perm() != 0700 {
			t.Fatal("requires an existing private canonical journal directory (0700)")
		}
		if aicostAcceptanceClaim(journal, "run-started") != nil {
			t.Fatal("journal already used or not durable; never retry an interrupted run")
		}
	}
	token := os.Getenv("AICOST_API_KEY")
	if mode == "offline" {
		token = "synthetic-acceptance-token"
	}
	if token == "" || token == "sk-" {
		t.Fatal("AICOST_API_KEY unavailable")
	}
	token = "sk-" + strings.TrimPrefix(token, "sk-")
	w := &aicostAcceptanceWire{mode: mode, journal: journal, token: token, cases: cases}
	mediaClient, mediaErr := aicost.NewClient(token, w.wrap)
	textClient, textErr := textstream.NewClient(token, w.wrap)
	ledger, ledgerErr := aicosttest.NewClient(token, w.wrap)
	if mediaErr != nil || textErr != nil || ledgerErr != nil {
		t.Fatal("upstream client configuration invalid")
	}
	visible, err := mediaClient.FetchModelIDs(ctx)
	if err != nil {
		t.Fatal("AICost read-only model visibility check failed")
	}
	for i := range cases {
		c := &cases[i]
		found := false
		for _, id := range visible {
			found = found || id == c.model
		}
		if !found {
			t.Fatalf("reviewed %s model not visible to this credential", c.kind)
		}
		aicostAcceptanceConfigure(t, ctx, pool, c)
	}
	if mode == "preflight" {
		t.Logf("preflight: fresh migrated PGlite, isolated wallet and Key, %d visible models configured; zero paid POSTs", len(cases))
		return
	}
	ref := AICostCredentialReference(token)
	s := &Service{DB: pool, XiaoxiaoOnly: true, AICostEnabled: true, Exits: map[string]UpstreamClients{models.AICostCatalogScope: {
		Text: textClient, Media: mediaClient, AICostBillingLedger: ledger, AICostCredentialRef: ref,
	}}}
	for i := range cases {
		c := &cases[i]
		if !t.Run(c.kind, func(t *testing.T) { aicostAcceptanceRunCase(t, ctx, pool, s, w, c, ref) }) && w.post == 0 {
			t.Fatal("blocked before wire; no later paid submission attempted")
		}
	}
}

func TestAICostAcceptanceJournalClaim(t *testing.T) {
	dir := t.TempDir()
	for _, file := range []string{"run-started", "text.post-attempted"} {
		if err := aicostAcceptanceClaim(dir, file); err != nil {
			t.Fatal("exclusive journal marker cannot be persisted")
		}
		if err := aicostAcceptanceClaim(dir, file); !errors.Is(err, os.ErrExist) {
			t.Fatal("journal marker was reusable")
		}
		info, err := os.Stat(filepath.Join(dir, file))
		if err != nil || info.Mode().Perm() != 0600 || info.Size() != 0 {
			t.Fatal("journal marker was not private and empty")
		}
	}
}

func aicostAcceptancePool(t *testing.T, ctx context.Context) *pgxpool.Pool {
	t.Helper()
	socket, marker := os.Getenv("AICOST_TEST_SOCKET"), os.Getenv("AICOST_TEST_DB_MARKER")
	info, err := os.Lstat(socket)
	decoded, markerErr := hex.DecodeString(marker)
	if err != nil || markerErr != nil || len(decoded) != 32 || !filepath.IsAbs(socket) || !strings.HasPrefix(filepath.Base(socket), "aicost-live-pglite-") ||
		!info.IsDir() || info.Mode().Perm() != 0700 || strings.ContainsAny(socket, "'\\ \r\n\t") {
		t.Fatal("requires private disposable Unix socket")
	}
	cfg, err := pgxpool.ParseConfig("host=" + socket + " port=5432 user=postgres dbname=postgres sslmode=disable")
	if err != nil || cfg.ConnConfig.Host != socket || len(cfg.ConnConfig.Fallbacks) != 0 {
		t.Fatal("requires private disposable Unix socket")
	}
	cfg.MaxConns = 1
	cfg.ConnConfig.DefaultQueryExecMode = pgx.QueryExecModeDescribeExec
	pool, err := pgxpool.NewWithConfig(ctx, cfg)
	if err != nil {
		t.Fatal("fixture pool unavailable")
	}
	t.Cleanup(pool.Close)
	var valid bool
	if err := pool.QueryRow(ctx, `SELECT marker=$1 FROM public.aicost_live_test_marker`, marker).Scan(&valid); err != nil || !valid || RequireAICostBillingSchema(ctx, pool) != nil {
		t.Fatal("not the isolated migrated fixture")
	}
	for _, seed := range []struct {
		sql  string
		args []any
	}{
		{`INSERT INTO public.operators(id,account,account_normalized,password_hash) VALUES ($1,'aicostfixtureoperator','aicostfixtureoperator','test')`, []any{aicostTestOperator}},
		{`INSERT INTO public.users(id,account,account_normalized,password_hash) VALUES ($1,'aicostfixtureuser','aicostfixtureuser','test')`, []any{aicostTestOwner}},
		{`INSERT INTO public.wallets(user_id,available_points) VALUES ($1,10)`, []any{aicostTestOwner}},
		{`INSERT INTO public.api_keys(id,user_id,alias,key_prefix,secret_hash,points_limit,model_access_mode) VALUES ($1,$2,'fixture','fixture','\x0102',5,'all')`, []any{aicostTestKey, aicostTestOwner}},
	} {
		if _, err := pool.Exec(ctx, seed.sql, seed.args...); err != nil {
			t.Fatal("fixture principal seeding failed")
		}
	}
	return pool
}

func aicostAcceptanceConfigure(t *testing.T, ctx context.Context, pool *pgxpool.Pool, c *aicostLiveCase) {
	t.Helper()
	store := models.NewCatalogStore(pool)
	markup := aicostTestMarkup
	// Synthetic operator reference deliberately differs from upstream: this
	// fixture tests adjustment from a provisional debit, not pricing guidance.
	rule := pricing.Rule{Unit: pricing.Request, PerRequest: "0.10"}
	capability := modeltemplate.Capability{ID: c.capID, Label: c.kind, Adapter: c.adapter}
	if c.raw != "" {
		capability.Parameters = []modeltemplate.Field{{Name: "prompt", Type: "text", Label: "prompt", Required: true}}
	}
	if c.kind == "video" {
		seconds := float64(c.params["seconds"].(int))
		capability.Parameters = append(capability.Parameters, modeltemplate.Field{Name: "duration_seconds", Type: "integer", Label: "seconds", Minimum: &seconds, Maximum: &seconds})
		if resolution, ok := c.params["resolution"].(string); ok {
			capability.Parameters = append(capability.Parameters, modeltemplate.Field{Name: "resolution", Type: "enum", Label: "resolution", Options: []string{resolution}, Required: true})
		}
	}
	mapping := channelmap.Config{Version: 1, SubmitPath: c.path, Request: map[string]string{"model": "model"}}
	for key := range c.params {
		mapping.Request[key] = key
	}
	if c.kind == "video" {
		mapping.TaskPath = "/v1/videos/{id}"
	}
	created, err := modeltemplate.New(pool).CreateOperatorModel(ctx, store, aicostTestOperator, models.AICostCatalogScope, modeltemplate.CreateOperatorModelInput{
		ModelID: c.model, RequestProtocol: c.protocol, PriceMode: models.AICostPlatformManualPrice, MarkupPercent: &markup, PricingRule: &rule,
		Template: modeltemplate.Template{SchemaVersion: 1, PlatformOwned: true, ChannelMapping: &mapping, Capabilities: []modeltemplate.Capability{capability}},
	})
	if err != nil {
		t.Fatalf("operator fixture configuration failed: %s (%T)", c.kind, err)
	}
	c.offering = created.View.OfferingID
	if err := store.SetOperatorAICostOfferingEnabled(ctx, aicostTestOperator, c.offering, true); err != nil {
		t.Fatalf("operator fixture listing failed: %s (%T)", c.kind, err)
	}
}

type aicostAcceptanceEvidence struct {
	Mode                  string   `json:"mode"`
	Modality              string   `json:"modality"`
	Model                 string   `json:"model"`
	Protocol              string   `json:"protocol"`
	POSTAttempts          int      `json:"post_attempts"`
	HTTPStatus            int      `json:"http_status,omitempty"`
	Fields                []string `json:"response_fields"`
	RequestIDCaptured     bool     `json:"request_id_captured"`
	ExactHeaderMatch      bool     `json:"exact_header_match"`
	TaskIDCaptured        bool     `json:"task_id_captured"`
	TaskGETs              int      `json:"task_gets"`
	TaskHTTPStatus        int      `json:"task_http_status,omitempty"`
	TaskState             string   `json:"task_status_category,omitempty"`
	OriginalBillGETs      int      `json:"original_bill_gets"`
	Delivery              string   `json:"delivery_status"`
	Settlement            string   `json:"settlement_status"`
	DirectURL             bool     `json:"direct_url"`
	OneHourExpiry         bool     `json:"one_hour_expiry"`
	ProvisionalPosted     bool     `json:"provisional_posted"`
	OriginalConfirmed     bool     `json:"exact_original_confirmed"`
	WalletKeyReconciled   bool     `json:"wallet_key_reconciled"`
	UniqueLedgerPosting   bool     `json:"unique_ledger_posting"`
	ReplayNoAdditionalGET bool     `json:"replay_no_additional_get"`
	Adjustment            string   `json:"adjustment"`
	TransportBlocked      int      `json:"transport_safety_blocks"`
	ElapsedSeconds        int      `json:"elapsed_seconds"`
}

func aicostAcceptanceRunCase(t *testing.T, ctx context.Context, pool *pgxpool.Pool, s *Service, w *aicostAcceptanceWire, c *aicostLiveCase, ref string) {
	t.Helper()
	ctx, cancel := context.WithTimeout(ctx, 4*time.Minute)
	defer cancel()
	w.active = c
	w.post, w.status, w.task, w.ledger, w.problems = 0, 0, 0, 0, 0
	w.taskHTTP, w.taskState = 0, ""
	w.requestID, w.taskID, w.headerID = "", "", ""
	w.fields = make(map[string]bool)
	started := time.Now()
	e := aicostAcceptanceEvidence{Mode: w.mode, Modality: c.kind, Model: c.model, Protocol: c.protocol, Delivery: "not_admitted", Settlement: "not_admitted", Adjustment: "unverified"}
	defer func() {
		e.POSTAttempts, e.HTTPStatus, e.TaskGETs, e.OriginalBillGETs, e.TransportBlocked = w.post, w.status, w.task, w.ledger, w.problems
		e.TaskHTTPStatus, e.TaskState = w.taskHTTP, w.taskState
		e.ElapsedSeconds = int(time.Since(started).Seconds())
		e.Fields = make([]string, 0, len(w.fields))
		for field := range w.fields {
			e.Fields = append(e.Fields, field)
		}
		slices.Sort(e.Fields)
		data, _ := json.Marshal(e)
		t.Logf("AICOST_ACCEPTANCE %s", data)
		if w.mode == "live" {
			path := filepath.Join(w.journal, c.kind+".evidence.json")
			if f, err := os.OpenFile(path, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600); err != nil {
				t.Error("could not persist sanitized evidence")
			} else {
				_, writeErr := f.Write(append(data, '\n'))
				if errors.Join(writeErr, f.Sync(), f.Close()) != nil {
					t.Error("could not sync sanitized evidence")
				}
			}
		}
	}()
	accepted := models.AcceptedModel{OfferingID: c.offering, LegacyID: c.offering}
	idem := "aicost-acceptance-" + c.kind
	var out SubmitResult
	var err error
	if c.raw == "" {
		body, _ := json.Marshal(c.params)
		out, err = s.Submit(ctx, SubmitRequest{UserID: aicostTestOwner, KeyID: aicostTestKey, ModelID: c.offering,
			AcceptedModel: accepted, IdempotencyKey: idem, Capability: "text", TextProtocol: TextOpenAI, Body: body}, func([]byte) error { return nil })
	} else {
		params := make(map[string]any, len(c.params)+1)
		for k, v := range c.params {
			params[k] = v
		}
		params["model"] = c.offering
		body, _ := json.Marshal(params)
		out, err = s.SubmitRawMedia(ctx, RawMediaRequest{UserID: aicostTestOwner, KeyID: aicostTestKey, AcceptedModel: accepted, IdempotencyKey: idem, Protocol: c.raw, Body: body})
	}
	if out.JobID == "" || w.post != 1 {
		if w.mode == "offline" {
			t.Fatalf("dispatch failed before wire: %v (%T)", err, err)
		}
		t.Fatal("dispatch did not produce exactly one wire attempt and a stored job")
	}
	item := pendingDispatch{UserID: aicostTestOwner, JobID: out.JobID}
	d, err := s.lookup(ctx, aicostTestOwner, aicostTestKey, out.JobID, false)
	if err != nil || d.AICostTerms == nil || d.AICostTerms.CredentialRef != ref {
		t.Fatal("missing persisted job or frozen same-token configuration")
	}
	w.requestID, w.taskID = d.RequestID, d.TaskID
	e.RequestIDCaptured, e.TaskIDCaptured = w.requestID != "", w.taskID != ""
	e.ExactHeaderMatch = e.RequestIDCaptured && w.headerID == w.requestID
	for {
		if c.raw != "" && e.TaskIDCaptured && e.Delivery != "delivered" && e.Delivery != "failed" {
			_ = scheduledDelivery(ctx, s, aicostTestOwner, aicostTestKey, out.JobID) // Exact stored task only; no POST retries.
		}
		if e.Settlement != "settled" {
			if err := scheduledAICostBilling(ctx, s, item, false); err != nil {
				t.Fatal("provisional posting check failed")
			}
		}
		if err := pool.QueryRow(ctx, `SELECT job_state.delivery_status,job_state.settlement_status,
			EXISTS (SELECT 1 FROM public.usage_records u WHERE u.job_id=j.id AND u.source='upstream_response')
			FROM public.generation_jobs j `+jobstate.Join+` WHERE j.id=$1`, out.JobID).Scan(&e.Delivery, &e.Settlement, &e.ProvisionalPosted); err != nil {
			t.Fatal("failed to project delivery and settlement")
		}
		// Prefer a provisional posting first if a receipt is ready, but never
		// condition exact billing on delivery (e.g. image only returned bytes).
		if e.ExactHeaderMatch && e.Settlement != "settled" {
			_ = scheduledAICostBilling(ctx, s, item, true) // paced, exact-ID GET only
		}
		var settled bool
		if err := pool.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM public.aicost_original_bills WHERE job_id=$1)`, out.JobID).Scan(&settled); err != nil {
			t.Fatal("original billing persistence check failed")
		}
		if (settled || !e.ExactHeaderMatch) && (e.Delivery == "delivered" || e.Delivery == "failed" || !e.TaskIDCaptured) {
			break
		}
		timer := time.NewTimer(16 * time.Second)
		if w.mode == "offline" {
			timer.Reset(10 * time.Millisecond)
		}
		select {
		case <-ctx.Done():
			timer.Stop()
		case <-timer.C:
		}
		if ctx.Err() != nil {
			break
		}
	}
	read, stop := context.WithTimeout(context.WithoutCancel(ctx), 10*time.Second)
	defer stop()
	if n := w.ledger; n != 0 {
		var exists bool
		if err := pool.QueryRow(read, `SELECT EXISTS (SELECT 1 FROM public.aicost_original_bills WHERE job_id=$1)`, out.JobID).Scan(&exists); err != nil {
			t.Fatal("settlement replay prerequisite not readable")
		}
		if exists {
			e.ReplayNoAdditionalGET = scheduledAICostBilling(read, s, item, true) == nil && n == w.ledger
		}
	}
	// Validate exact quota math and frozen markup independently of the Go calculator.
	if err := pool.QueryRow(read, `SELECT job_state.delivery_status,job_state.settlement_status,
		COALESCE(b.request_id=c.upstream_request_id AND b.provider_model=c.upstream_model_id AND c.aicost_credential_ref=$2
		 AND c.reconciliation_status='matched' AND b.markup_percent=25
		 AND b.final_points=trunc((b.consume_quota-b.refund_quota)*1.25/b.quota_per_unit,6)
		 AND j.due_points=b.final_points AND j.charged_points-j.refunded_points=b.final_points AND j.reserved_points=0
		 AND u.source='upstream_log' AND u.upstream_request_id=c.upstream_request_id AND u.user_charged_points=b.final_points,false),
		COALESCE(b.delta_points=0 OR EXISTS (SELECT 1 FROM public.wallet_ledger a WHERE a.source_id=b.id AND a.settled_ledger_job_id=j.id
		 AND a.entry_type='generation_aicost_adjustment' AND a.delta_available=-b.delta_points AND a.delta_reserved=0),false)
		 AND (SELECT count(*) FROM public.wallet_ledger a WHERE a.source_id=j.id AND a.entry_type='generation_charge')=1
		 AND (SELECT count(*) FROM public.wallet_ledger a WHERE a.settled_ledger_job_id=j.id AND a.entry_type='generation_aicost_adjustment')=CASE WHEN b.delta_points<>0 THEN 1 ELSE 0 END,
		CASE WHEN b.delta_points>0 THEN 'debit' WHEN b.delta_points<0 THEN 'refund' WHEN b.delta_points=0 THEN 'none' ELSE 'unverified' END,
		COALESCE(j.result_expires_at-j.task_completed_at BETWEEN interval '59 minutes 55 seconds' AND interval '60 minutes 5 seconds',false)
		FROM public.generation_jobs j `+jobstate.Join+` JOIN public.upstream_calls c ON c.job_id=j.id AND c.sequence_no=1
		LEFT JOIN public.aicost_original_bills b ON b.job_id=j.id AND b.call_id=c.id
		LEFT JOIN public.usage_records u ON u.job_id=j.id AND u.upstream_call_id=c.id AND u.sequence_no=1 WHERE j.id=$1`, out.JobID, ref).
		Scan(&e.Delivery, &e.Settlement, &e.OriginalConfirmed, &e.UniqueLedgerPosting, &e.Adjustment, &e.OneHourExpiry); err != nil {
		t.Fatal("failed to verify original bill and unique wallet entries")
	}
	if err := pool.QueryRow(read, `SELECT w.available_points=10-k.consumed_points-w.reserved_points AND k.consumed_points=
		(SELECT COALESCE(sum(j.charged_points-j.refunded_points),0) FROM public.generation_jobs j WHERE j.api_key_id=k.id)
		AND k.consumed_points<=k.points_limit
		AND w.reserved_points=(SELECT COALESCE(sum(j.reserved_points),0) FROM public.generation_jobs j WHERE j.user_id=w.user_id)
		FROM public.wallets w JOIN public.api_keys k ON k.user_id=w.user_id WHERE w.user_id=$1 AND k.id=$2`, aicostTestOwner, aicostTestKey).Scan(&e.WalletKeyReconciled); err != nil {
		t.Fatal("failed to verify wallet and isolated platform Key")
	}
	if c.raw != "" && e.Delivery == "delivered" {
		d, err := s.lookup(read, aicostTestOwner, aicostTestKey, out.JobID, false)
		if err == nil {
			_, err = readAICostDirectURL(d, time.Now())
			e.DirectURL = err == nil
		}
	}
	if w.problems != 0 || w.status < 200 || w.status >= 300 || !e.ExactHeaderMatch || !e.OriginalConfirmed || !e.UniqueLedgerPosting || !e.ReplayNoAdditionalGET || !e.WalletKeyReconciled || e.Settlement != "settled" {
		t.Error("real-wire shape or final billing did not verify; do not resubmit")
	}
	if e.Delivery != "delivered" || c.raw != "" && (!e.DirectURL || !e.OneHourExpiry) || c.raw == RawVideo && (!e.TaskIDCaptured || w.task == 0) {
		t.Error("delivery or direct-link expiry did not verify; do not resubmit")
	}
}
