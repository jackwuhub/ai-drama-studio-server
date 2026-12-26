package httpapi

import (
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"ai-drama-studio-server/internal/apikey"
	"ai-drama-studio-server/internal/auth"
	"ai-drama-studio-server/internal/generation"
	"ai-drama-studio-server/internal/models"
	"ai-drama-studio-server/internal/skills"
	"ai-drama-studio-server/internal/textstream"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

// Run with SKILL_SCENE_TEST_SOCKET_DIR pointing to a private mktemp -d
// directory named skill-scene-* containing a disposable server's .s.PGSQL.5432
// Unix socket (e.g. pglite-server --db=memory:// --path=...). No DSN is read.
func TestSkillSceneHTTP(t *testing.T) {
	ctx, pool := skillSceneDB(t)
	const password = "skill-scene-42"
	authn, err := auth.New(pool, "skill-scene-test-secret-not-for-production")
	if err != nil {
		t.Fatal(err)
	}
	user, err := authn.Register(ctx, "skillviewer", password, "")
	if err != nil {
		t.Fatal(err)
	}
	operator, err := authn.BootstrapOperator(ctx, "skilladmin", password)
	if err != nil {
		t.Fatal(err)
	}
	login := func(domain auth.Domain, account string) string {
		t.Helper()
		tokens, err := authn.Login(ctx, domain, account, password)
		if err != nil {
			t.Fatal(err)
		}
		return tokens.AccessToken
	}
	userToken, operatorToken := login(auth.User, user.Account), login(auth.Operator, operator.Account)
	keys := apikey.New(pool)
	key, err := keys.Create(ctx, user.ID, apikey.CreateInput{Alias: "scene-test"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := pool.Exec(ctx, `UPDATE public.wallets SET available_points=1000 WHERE user_id=$1`, user.ID); err != nil {
		t.Fatal(err)
	}
	seedSkillSceneModel(t, ctx, pool, operator.ID)

	const cameraID = "cinema.ozu-low-angle"
	const cameraPath = "library/cinema/ozu-low-angle/camera"
	const camera = "PRIVATE_CAMERA_SELECTION"
	const standalonePath = "h3/standalone/reference.yaml"
	const standalone = "PRIVATE_ADMIN_ONLY_REFERENCE"
	const baseMotion = "PRIVATE_CAMERA_MOTION"
	const baseStill = "PRIVATE_CAMERA_STILL"
	const sceneArt = "PRIVATE_SCENE_ART"
	const userPrompt = "A quiet train platform at dawn."
	manuals := skills.NewManualStore(pool)
	for path, document := range map[string]string{
		"core/00_project_contract":                  "PRIVATE_PROJECT_CONTRACT",
		"core/47_camera_essentials":                 "PRIVATE_UNSCOPED_CAMERA\n\n## 已定演出的摄影\nPRIVATE_CAMERA_ESSENTIALS",
		"core/50_asset_prompt_adapter":              "PRIVATE_ASSET_ADAPTER\n\n## 基础资产图通用保真\nPRIVATE_ASSET_FIDELITY\n\n## 一、视觉锚点\nPRIVATE_OTHER_ADAPTER_SECTION",
		"core/15_prose_policy":                      "## 大纲与剧本的语体\nPRIVATE_WRITER_TONE\n## 其他\nPRIVATE_NOT_WRITER_TONE",
		"core/12_source_modes":                      "## 小说 / 故事改编\nPRIVATE_NOVEL_RULE\n## 新闻 / 真实事件\nPRIVATE_NEWS_RULE",
		"core/30_screenwriter":                      "PRIVATE_SCREENWRITER",
		"core/10_outline_architect":                 "PRIVATE_OUTLINE",
		"core/13_idea_development.md":               "PRIVATE_IDEA",
		"core/16_script_ingest":                     "PRIVATE_INGEST",
		"core/17_script_split":                      "PRIVATE_SPLIT",
		"core/entity_character_design":              "PRIVATE_ENTITIES",
		"core/25_derivative_assets":                 "PRIVATE_DERIVATIVES",
		"vprompt/generic":                           "## 定稿提示词精修\nPRIVATE_VIDEO_GENERIC",
		"vprompt/kling":                             "## 定稿提示词精修\nPRIVATE_VIDEO_KLING",
		"vprompt/performance":                       "## 定稿提示词精修\nPRIVATE_VIDEO_PERFORMANCE",
		"library/combat/action-staging.md":          "PRIVATE_STAGING",
		"library/directing/opening-rules.md":        "PRIVATE_FIRST_EPISODE",
		"library/cinema/_base":                      baseMotion + "\n\n## 附录 C\n" + baseStill,
		"library/cinema/_nature":                    "PRIVATE_CAMERA_NATURE",
		"library/cinema/_taxonomy":                  "PRIVATE_CAMERA_TAXONOMY",
		"library/cinema/_vocabulary":                "PRIVATE_CAMERA_VOCABULARY",
		"library/story/wuxia/narrative":             "PRIVATE_STORY_ONLY",
		"library/story/wuxia/world.json":            `{"label":"武侠","axioms":["PRIVATE_WORLD_AXIOM"],"recommendations":["PRIVATE_WORLD_RECOMMENDATION"]}`,
		"library/art/ink-wash/style":                "PRIVATE_ART_STYLE",
		"library/art/ink-wash/art_prompt/art_scene": sceneArt,
		"library/era/tang.md":                       "PRIVATE_ERA_STYLE",
		cameraPath:                                  camera, standalonePath: "reference: " + standalone,
	} {
		if _, err := manuals.PutBuiltin(ctx, path, document); err != nil {
			t.Fatalf("seed %s: %v", path, err)
		}
	}

	var dispatched []string
	upstream, err := textstream.NewClient("fixture-only-credential", func(http.RoundTripper) http.RoundTripper {
		return skillSceneTransport(func(req *http.Request) (*http.Response, error) {
			var body struct {
				Model    string
				Stream   bool
				Skill    json.RawMessage
				Messages []struct{ Role, Content string }
			}
			if err := json.NewDecoder(req.Body).Decode(&body); err != nil {
				t.Fatal(err)
			}
			if req.Method != http.MethodPost || req.URL.Path != "/v1/chat/completions" || body.Model != "scene-upstream" || len(body.Skill) != 0 ||
				len(body.Messages) < 1 || body.Messages[len(body.Messages)-1].Role != "user" || body.Messages[len(body.Messages)-1].Content != userPrompt {
				t.Fatalf("incorrect outbound request: %s %s %+v", req.Method, req.URL.Path, body)
			}
			var system string
			for _, message := range body.Messages[:len(body.Messages)-1] {
				if message.Role != "system" {
					t.Fatalf("unexpected message role: %s", message.Role)
				}
				system += message.Content
			}
			dispatched = append(dispatched, system)
			if body.Stream {
				response := "data: {\"object\":\"chat.completion.chunk\",\"choices\":[{\"index\":0,\"delta\":{\"content\":\"mock completion\"}}]}\n\n" +
					"data: {\"object\":\"chat.completion.chunk\",\"choices\":[],\"usage\":{\"prompt_tokens\":10,\"completion_tokens\":20,\"total_tokens\":30}}\n\ndata: [DONE]\n\n"
				return &http.Response{StatusCode: http.StatusOK, Header: http.Header{"Content-Type": {"text/event-stream"}}, Body: io.NopCloser(strings.NewReader(response))}, nil
			}
			response := `{"id":"mock-response","object":"chat.completion","model":"scene-upstream","choices":[{"index":0,"message":{"role":"assistant","content":"mock completion"},"finish_reason":"stop"}],"usage":{"prompt_tokens":10,"completion_tokens":20,"total_tokens":30}}`
			return &http.Response{StatusCode: http.StatusOK, Header: http.Header{"Content-Type": {"application/json"}}, Body: io.NopCloser(strings.NewReader(response))}, nil
		})
	})
	if err != nil {
		t.Fatal(err)
	}
	service := &generation.Service{DB: pool, Manuals: &manuals, Text: upstream, CredentialScope: generation.PrimaryCredentialScope}
	router := NewBusinessRouter(slog.New(slog.NewTextHandler(io.Discard, nil)), pool.Ping, authn, BusinessServices{
		Manuals: &manuals, Keys: keys, Generation: service, PublicModels: models.NewPublicStore(pool),
	})
	requestNumber := 0
	request := func(method, path, token, body string, status int) *httptest.ResponseRecorder {
		t.Helper()
		requestNumber++
		r := httptest.NewRequest(method, path, strings.NewReader(body)).WithContext(ctx)
		r.Header.Set("Idempotency-Key", "skill-scene-"+strconv.Itoa(requestNumber))
		if token != "" {
			r.Header.Set("Authorization", "Bearer "+token)
		}
		if body != "" {
			r.Header.Set("Content-Type", "application/json")
		}
		w := httptest.NewRecorder()
		router.ServeHTTP(w, r)
		if w.Code != status {
			t.Fatalf("%s %s: got %d, want %d: %s", method, path, w.Code, status, w.Body)
		}
		return w
	}
	decode := func(w *httptest.ResponseRecorder, dest any) {
		t.Helper()
		if err := json.Unmarshal(w.Body.Bytes(), dest); err != nil {
			t.Fatalf("decode response %q: %v", w.Body, err)
		}
	}
	for _, tc := range []struct {
		query string
		want  []string
	}{
		{"stage=storyboard&phase=photography", []string{cameraID}},
		{"stage=asset_prompt&asset_kind=scene", []string{"art.ink-wash", cameraID, "era.tang", "story.wuxia"}},
		{"stage=asset_prompt&asset_kind=character", []string{"art.ink-wash", "era.tang", "story.wuxia"}},
		{"stage=storyboard&phase=direct_photography", []string{cameraID}},
		{"stage=script&source_mode=script", nil},
		{"stage=entities", []string{"art.ink-wash", "era.tang", "story.wuxia"}},
	} {
		w := request(http.MethodGet, "/api/v1/skills?"+tc.query, userToken, "", http.StatusOK)
		var result struct{ Items []skills.WailsOption }
		decode(w, &result)
		var ids []string
		for _, opt := range result.Items {
			kind, _, _ := strings.Cut(opt.ID, ".")
			if opt.Kind != kind || opt.Label == "" {
				t.Fatalf("invalid option metadata: %+v", opt)
			}
			ids = append(ids, opt.ID)
		}
		slices.Sort(ids)
		if !slices.Equal(ids, tc.want) || strings.Contains(w.Body.String(), "PRIVATE_") {
			t.Fatalf("%s: want %v without private manuals, got %s", tc.query, tc.want, w.Body)
		}
	}
	request(http.MethodGet, "/api/v1/skills?stage=asset_prompt&phase=photography", userToken, "", http.StatusUnprocessableEntity)
	request(http.MethodGet, "/api/v1/skills/stages", userToken, "", http.StatusOK)
	w := request(http.MethodGet, "/api/v1/skills/options?stage=storyboard", userToken, "", http.StatusOK)
	if !strings.Contains(w.Body.String(), cameraID) || strings.Contains(w.Body.String(), "PRIVATE_") {
		t.Fatal("legacy catalog did not return safe photography options")
	}

	const library = "/api/v1/admin/skill-library"
	detail := library + "?path=" + url.QueryEscape(standalonePath)
	for _, path := range []string{library, detail} {
		request(http.MethodGet, path, "", "", http.StatusUnauthorized)
		request(http.MethodGet, path, userToken, "", http.StatusUnauthorized)
	}
	w = request(http.MethodGet, library, operatorToken, "", http.StatusOK)
	var list skills.ManualLibrary
	decode(w, &list)
	if w.Header().Get("Cache-Control") != "no-store" || strings.Contains(w.Body.String(), "PRIVATE_") || strings.Contains(w.Body.String(), `"body"`) ||
		!slices.ContainsFunc(list.Items, func(item skills.ManualSummary) bool { return item.Path == standalonePath && item.Format == "text" }) ||
		!slices.ContainsFunc(list.Items, func(item skills.ManualSummary) bool { return item.Path == cameraPath && item.Format == "markdown" }) {
		t.Fatalf("expected metadata-only library including non-curated source files: %s", w.Body)
	}
	w = request(http.MethodGet, detail, operatorToken, "", http.StatusOK)
	var doc skills.ManualDocument
	decode(w, &doc)
	if w.Header().Get("Cache-Control") != "no-store" || doc.Path != standalonePath || doc.Body != "reference: "+standalone || doc.Source != "builtin" || doc.Revision != 1 {
		t.Fatalf("incorrect operator-only document: %+v", doc)
	}

	const rehearsal = "/api/v1/admin/skill-rehearsal"
	request(http.MethodPost, rehearsal, userToken, `{"stage":"storyboard","phase":"photography"}`, http.StatusUnauthorized)
	for i, tc := range []struct {
		selection      string
		want, avoid    []string
		partPath, part string
	}{
		{`"stage":"storyboard","phase":"photography","option_ids":["` + cameraID + `"]`,
			[]string{camera, baseMotion, "PRIVATE_CAMERA_ESSENTIALS"}, []string{sceneArt, "PRIVATE_STORY_ONLY", "PRIVATE_UNSCOPED_CAMERA"},
			"core/47_camera_essentials", "已定演出的摄影"},
		{`"stage":"asset_prompt","asset_kind":"scene","option_ids":["art.ink-wash","` + cameraID + `","era.tang"]`,
			[]string{camera, baseStill, sceneArt, "PRIVATE_ERA_STYLE", "PRIVATE_ASSET_FIDELITY"}, []string{baseMotion, "PRIVATE_STORY_ONLY", "PRIVATE_ASSET_ADAPTER", "PRIVATE_OTHER_ADAPTER_SECTION"},
			"library/cinema/_base", "appendix_c"},
		{`"profile":"wails-v1","stage":"storyboard","phase":"direct_photography","option_ids":["` + cameraID + `"]`,
			[]string{camera, baseMotion, "PRIVATE_CAMERA_ESSENTIALS"}, []string{"PRIVATE_PROJECT_CONTRACT", "PRIVATE_UNSCOPED_CAMERA", "保留切点"},
			"core/47_camera_essentials", "已定演出的摄影"},
		{`"profile":"wails-v1","stage":"asset_prompt","asset_kind":"scene","option_ids":["art.ink-wash","` + cameraID + `","era.tang","story.wuxia"]`,
			[]string{camera, baseStill, sceneArt, "PRIVATE_ERA_STYLE", "PRIVATE_WORLD_AXIOM", "PRIVATE_ASSET_FIDELITY"}, []string{baseMotion, "PRIVATE_ASSET_ADAPTER", "PRIVATE_OTHER_ADAPTER_SECTION", "PRIVATE_PROJECT_CONTRACT", "PRIVATE_WORLD_RECOMMENDATION"},
			"library/cinema/_base", "appendix_c"},
		{`"profile":"wails-v1","stage":"script","source_mode":"novel","episode":1,"option_ids":["` + cameraID + `"]`,
			[]string{"PRIVATE_WRITER_TONE", "PRIVATE_NOVEL_RULE", "PRIVATE_FIRST_EPISODE", "PRIVATE_SCREENWRITER"}, []string{camera, "PRIVATE_NOT_WRITER_TONE", "PRIVATE_NEWS_RULE"},
			"core/15_prose_policy", "大纲与剧本的语体"},
	} {
		w := request(http.MethodPost, rehearsal, operatorToken, `{`+tc.selection+`}`, http.StatusOK)
		var trace struct {
			Manuals        []skills.SkillManualRef `json:"manuals"`
			AssembledBytes int                     `json:"assembled_bytes"`
		}
		decode(w, &trace)
		if len(dispatched) != i || w.Header().Get("Cache-Control") != "no-store" || strings.Contains(w.Body.String(), "PRIVATE_") ||
			!slices.ContainsFunc(trace.Manuals, func(m skills.SkillManualRef) bool { return m.Path == tc.partPath && m.Part == tc.part }) ||
			!slices.ContainsFunc(trace.Manuals, func(m skills.SkillManualRef) bool { return m.Path == cameraPath && m.Revision == 1 }) {
			t.Fatalf("incorrect metadata-only rehearsal or unexpected dispatch: %s", w.Body)
		}
		body := `{"model":"scene-public","stream":false,"messages":[{"role":"user","content":"` + userPrompt + `"}],"skill":{` + tc.selection + `}}`
		w = request(http.MethodPost, "/v1/chat/completions", key.Secret, body, http.StatusOK)
		if len(dispatched) != i+1 || !strings.Contains(w.Body.String(), "mock completion") || strings.Contains(w.Body.String(), "PRIVATE_") {
			t.Fatalf("incorrect dispatch or public response: calls=%d body=%s", len(dispatched), w.Body)
		}
		if trace.AssembledBytes != len(dispatched[i]) {
			t.Errorf("rehearsal assembled %d bytes, upstream system message has %d", trace.AssembledBytes, len(dispatched[i]))
		}
		for _, marker := range tc.want {
			if !strings.Contains(dispatched[i], marker) {
				t.Errorf("%s: outbound system prompt missing %s", tc.selection, marker)
			}
		}
		for _, marker := range append(tc.avoid, standalone, userPrompt) {
			if strings.Contains(dispatched[i], marker) {
				t.Errorf("%s: unrelated content in outbound system prompt: %s", tc.selection, marker)
			}
		}
	}

	// Exercise every published scene through authentication, database-backed
	// assembly, the gateway and a local upstream in both response modes.
	for _, tc := range []struct {
		name, skill, marker string
	}{
		{"outline novel", `{"stage":"outline","source_mode":"novel","option_ids":["story.wuxia"]}`, "PRIVATE_OUTLINE"},
		{"outline idea", `{"stage":"outline","source_mode":"idea"}`, "PRIVATE_IDEA"},
		{"outline script", `{"stage":"outline","source_mode":"script"}`, "PRIVATE_SPLIT"},
		{"script first", `{"stage":"script","source_mode":"novel","episode":1,"option_ids":["story.wuxia","art.ink-wash","era.tang","cinema.ozu-low-angle"]}`, "PRIVATE_FIRST_EPISODE"},
		{"script later", `{"stage":"script","source_mode":"novel","episode":2}`, "PRIVATE_SCREENWRITER"},
		{"script idea", `{"stage":"script","source_mode":"idea"}`, "PRIVATE_IDEA"},
		{"script poem", `{"stage":"script","source_mode":"poem"}`, "PRIVATE_SCREENWRITER"},
		{"script news", `{"stage":"script","source_mode":"news"}`, "PRIVATE_SCREENWRITER"},
		{"script sequel", `{"stage":"script","source_mode":"sequel"}`, "PRIVATE_SCREENWRITER"},
		{"script ingest", `{"stage":"script","source_mode":"script"}`, "PRIVATE_INGEST"},
		{"entities", `{"stage":"entities","option_ids":["story.wuxia","art.ink-wash","era.tang"]}`, "PRIVATE_ENTITIES"},
		{"derivatives", `{"stage":"derivatives"}`, "PRIVATE_DERIVATIVES"},
		{"draft", `{"stage":"storyboard","phase":"draft"}`, ""},
		{"photography", `{"stage":"storyboard","phase":"photography","option_ids":["cinema.ozu-low-angle"]}`, camera},
		{"direct photography", `{"stage":"storyboard","phase":"direct_photography","option_ids":["cinema.ozu-low-angle"]}`, camera},
		{"character", `{"stage":"asset_prompt","asset_kind":"character","option_ids":["art.ink-wash","era.tang"]}`, "PRIVATE_ASSET_FIDELITY"},
		{"scene", `{"stage":"asset_prompt","asset_kind":"scene","option_ids":["art.ink-wash","cinema.ozu-low-angle"]}`, sceneArt},
		{"prop", `{"stage":"asset_prompt","asset_kind":"prop","option_ids":["art.ink-wash"]}`, "PRIVATE_ASSET_FIDELITY"},
		{"video generic", `{"stage":"video_prompt","phase":"locked_refinement"}`, "PRIVATE_VIDEO_GENERIC"},
		{"video selected", `{"stage":"video_prompt","phase":"locked_refinement","option_ids":["video_profile.kling"]}`, "PRIVATE_VIDEO_KLING"},
	} {
		for _, stream := range []bool{false, true} {
			before := len(dispatched)
			body := `{"model":"scene-public","stream":` + strconv.FormatBool(stream) + `,"messages":[{"role":"user","content":"` + userPrompt + `"}],"skill":` + tc.skill + `}`
			w := request(http.MethodPost, "/v1/chat/completions", key.Secret, body, http.StatusOK)
			if len(dispatched) != before+1 || tc.marker != "" && !strings.Contains(dispatched[before], tc.marker) ||
				strings.Contains(w.Body.String(), "PRIVATE_") || !strings.Contains(w.Body.String(), "mock completion") {
				t.Fatalf("%s stream=%v: incorrect dispatch or response", tc.name, stream)
			}
			if stream && !strings.Contains(w.Body.String(), "data: [DONE]") {
				t.Fatalf("%s: missing SSE completion: %s", tc.name, w.Body)
			}
			raw, err := base64.RawURLEncoding.DecodeString(w.Header().Get("X-Skill-Manifest"))
			digest := sha256.Sum256(raw)
			if err != nil || !json.Valid(raw) || w.Header().Get("X-Skill-Manifest-Sha256") != hex.EncodeToString(digest[:]) {
				t.Fatalf("%s stream=%v: invalid manifest", tc.name, stream)
			}
		}
	}
	for _, invalid := range []string{
		`{"stage":"storyboard","phase":"draft","option_ids":["cinema.ozu-low-angle"]}`,
		`{"stage":"asset_prompt","asset_kind":"character","option_ids":["cinema.ozu-low-angle"]}`,
		`{"stage":"script","source_mode":"script","option_ids":["story.wuxia"]}`,
		`{"stage":"video_prompt","phase":"locked_refinement","option_ids":["art.ink-wash"]}`,
	} {
		before := len(dispatched)
		body := `{"model":"scene-public","messages":[{"role":"user","content":"` + userPrompt + `"}],"skill":` + invalid + `}`
		request(http.MethodPost, "/v1/chat/completions", key.Secret, body, http.StatusBadRequest)
		if len(dispatched) != before {
			t.Fatal("invalid scene was dispatched")
		}
	}
	for _, skill := range []string{
		`{"stage":"script","source_mode":"script"}`,
		`{"stage":"storyboard","option_ids":["cinema.ozu-low-angle"]}`,
		`{"stage":"video_prompt","option_ids":["video_profile.kling"]}`,
	} {
		before := len(dispatched)
		body := `{"model_id":"scene-public","capability":"text","body":{"stream":true,"messages":[{"role":"user","content":"` + userPrompt + `"}]},"skill":` + skill + `}`
		w := request(http.MethodPost, "/v1/generations", key.Secret, body, http.StatusOK)
		if len(dispatched) != before+1 || !strings.Contains(w.Body.String(), "event: result") || !strings.Contains(w.Body.String(), "mock completion") {
			t.Fatalf("legacy stream failed for %s", skill)
		}
	}
}

type skillSceneTransport func(*http.Request) (*http.Response, error)

func (f skillSceneTransport) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

func skillSceneDB(t *testing.T) (context.Context, *pgxpool.Pool) {
	t.Helper()
	dir := os.Getenv("SKILL_SCENE_TEST_SOCKET_DIR")
	if dir == "" {
		t.Skip("SKILL_SCENE_TEST_SOCKET_DIR not configured (requires disposable PostgreSQL)")
	}
	info, err := os.Lstat(dir)
	if err != nil || !filepath.IsAbs(dir) || !strings.HasPrefix(filepath.Base(dir), "skill-scene-") || !info.IsDir() || info.Mode().Perm() != 0700 {
		t.Fatal("requires a private disposable skill-scene-* socket directory")
	}
	ctx, cancel := context.WithTimeout(t.Context(), 40*time.Second)
	t.Cleanup(cancel)
	pool, err := pgxpool.New(ctx, "postgres://postgres@/postgres?sslmode=disable&pool_max_conns=1&host="+url.QueryEscape(dir))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(pool.Close)
	var fresh bool
	if err := pool.QueryRow(ctx, `SELECT inet_server_addr() IS NULL AND NOT EXISTS
		(SELECT 1 FROM pg_catalog.pg_tables WHERE schemaname='public')`).Scan(&fresh); err != nil || !fresh {
		t.Fatalf("requires a fresh socket-only database: %v", err)
	}
	migrations, err := filepath.Glob("../../migrations/[0-9]*.sql")
	if err != nil || len(migrations) == 0 {
		t.Fatalf("locate migrations: %v", err)
	}
	for _, name := range migrations {
		sql, err := os.ReadFile(name)
		if err != nil {
			t.Fatal(err)
		}
		base := filepath.Base(name)
		version, err := strconv.Atoi(strings.SplitN(base, "_", 2)[0])
		if err != nil {
			t.Fatal(err)
		}
		if err := pgx.BeginFunc(ctx, pool, func(tx pgx.Tx) error {
			if _, err := tx.Exec(ctx, string(sql), pgx.QueryExecModeSimpleProtocol); err != nil {
				return err
			}
			_, err := tx.Exec(ctx, `INSERT INTO public.schema_migrations(version,name,checksum) VALUES ($1,$2,repeat('0',64)) ON CONFLICT (version) DO NOTHING`, version, base)
			return err
		}); err != nil {
			t.Fatalf("apply %s: %v", base, err)
		}
	}
	return ctx, pool
}

func seedSkillSceneModel(t *testing.T, ctx context.Context, pool *pgxpool.Pool, operator string) {
	t.Helper()
	const offering = "946cbb00-0000-4000-8000-000000000001"
	const receipt = "946cbb00-0000-4000-8000-000000000002"
	const model = "scene-upstream"
	const spec = `{"model_name":"scene-upstream","model_type":"language","quota_type":0,"model_ratio":1,"completion_ratio":1,"enable_groups":["fixture"],"group_ratios":{"fixture":1}}`
	const pricing = `{"unit":"token","per_1000_uncached_input":"2","per_1000_output":"3"}`
	const constraints = `{"activation_max_output_tokens":1024,"platform_text_config_version":1,"text_wire_protocols":["openai_chat"],"aicost_billing":{"group":"fixture","quota_per_usd":500000}}`
	source, err := json.Marshal(models.PriceSource{Provider: "aicost", ModelID: model, SnapshotID: receipt,
		Specification: json.RawMessage(spec), Group: "fixture", PriceMultiplier: "1", BillingMode: models.BillingResponseUsage,
		AICostBilling: &models.AICostBilling{Group: "fixture", QuotaPerUSD: 500000, PointsPerUSD: "1", MarkupPercent: "0"}})
	if err != nil {
		t.Fatal(err)
	}
	exec := func(query string, args ...any) {
		t.Helper()
		if _, err := pool.Exec(ctx, query, args...); err != nil {
			t.Fatal(err)
		}
	}
	exec(`INSERT INTO public.model_source_receipts(id,source_scope,catalog_version,fetch_status,fetched_at,manual_spec_digest)
		VALUES($1,'primary-token','operator-manual-aicost-v1','succeeded',clock_timestamp(),sha256(convert_to($2::jsonb::text,'UTF8')))`, receipt, spec)
	exec(`INSERT INTO public.model_offerings(id,upstream_model_id,upstream_snapshot_id,display_name,capability,channel_scope,created_by,updated_by)
		VALUES($1,$2,$3,'Scene fixture','text','primary-token',$4,$4)`, offering, model, receipt, operator)
	exec(`INSERT INTO public.model_public_call_names(call_name,offering_id,is_primary) VALUES ('scene-public',$1,true)`, offering)
	exec(`INSERT INTO public.model_current_configurations(offering_id,billing_unit,pricing_rule,upstream_reference,verified_channel_scope,
		endpoint_type,execution_constraints,public_parameters,public_price_rule,max_points,updated_by)
		VALUES($1,'token',$2,$3,'primary-token','chat',$4,'{}','fixture',0,$5)`, offering, pricing, source, constraints, operator)
	exec(`UPDATE public.model_offerings SET status='published',published_at=clock_timestamp() WHERE id=$1`, offering)
}
