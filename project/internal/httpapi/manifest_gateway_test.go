package httpapi

import (
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"ai-drama-studio-server/internal/generation"
	"ai-drama-studio-server/internal/skills"
	"github.com/gin-gonic/gin"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
)

type receiptFixtureDB struct{}
type receiptMissingRow struct{}

func (receiptMissingRow) Scan(...any) error { return pgx.ErrNoRows }

type receiptFixtureRows struct {
	pgx.Rows
	index int
	rows  [][]any
}

type receiptWorkbenchStub struct{ wailsSkillStub }

func (receiptWorkbenchStub) AssembleTextSystem(ctx context.Context, req skills.StageRequest) (string, error) {
	return (skills.ManualStore{DB: receiptFixtureDB{}}).AssembleTextSystem(ctx, req)
}

func TestReceiptPreviewUsesAssembledManifest(t *testing.T) {
	router := gin.New()
	registerSkillWorkbenchCatalog(router.Group("/api/v1/admin"), receiptWorkbenchStub{}, wailsSkillStub{})
	w := httptest.NewRecorder()
	router.ServeHTTP(w, httptest.NewRequest(http.MethodPost, "/api/v1/admin/skill-rehearsal",
		strings.NewReader(`{"stage":"entities","option_ids":["art.guofeng-3d"]}`)))
	var response struct {
		Headers  map[string]string `json:"manifest_headers"`
		Manifest json.RawMessage   `json:"manifest"`
	}
	if w.Code != http.StatusOK || json.Unmarshal(w.Body.Bytes(), &response) != nil {
		t.Fatalf("preview failed: %d", w.Code)
	}
	raw, err := base64.RawURLEncoding.DecodeString(response.Headers["X-Skill-Manifest"])
	if err != nil || string(raw) != string(response.Manifest) || !strings.Contains(string(raw), `"image_style"`) {
		t.Fatal("preview differs from receipt header")
	}
}

func (receiptFixtureDB) QueryRow(context.Context, string, ...any) pgx.Row { return receiptMissingRow{} }
func (receiptFixtureDB) Exec(context.Context, string, ...any) (pgconn.CommandTag, error) {
	panic("unexpected write")
}
func (receiptFixtureDB) Query(context.Context, string, ...any) (pgx.Rows, error) {
	return &receiptFixtureRows{rows: [][]any{
		{"core/entity_character_design", "entity contract", "builtin", int64(1)},
		{"core/50_asset_prompt_adapter", "## 基础资产图通用保真\nadapter reference", "builtin", int64(1)},
		{"library/art/guofeng-3d/style", "---\nasset_medium: cg\nasset_surface: stylized Chinese feature CG, sculpted volume, restrained material-specific highlights\nstyle_tags_en: Guofeng 3D feature animation, stylized CG 3D render, 3D animated feature film, CG animation character, Chinese 3D animation pipeline\n---\nstyle", "builtin", int64(1)},
		{"library/art/photoreal-commercial/style", "---\nasset_surface: commercial surface\nstyle_tags_en: commercial photorealistic photography and realistic film render\n---\nstyle", "builtin", int64(1)},
		{"library/story/comedy/narrative", "comedy reference", "builtin", int64(1)},
		{"library/era/tang.md", "era reference", "builtin", int64(1)},
	}}, nil
}
func (r *receiptFixtureRows) Next() bool {
	if r.index >= len(r.rows) {
		return false
	}
	r.index++
	return true
}
func (r *receiptFixtureRows) Scan(dest ...any) error {
	row := r.rows[r.index-1]
	*dest[0].(*string), *dest[1].(*string), *dest[2].(*string), *dest[3].(*int64) = row[0].(string), row[1].(string), row[2].(string), row[3].(int64)
	return nil
}
func (r *receiptFixtureRows) Close()     {}
func (r *receiptFixtureRows) Err() error { return nil }

func TestSelectedArtReceiptAtChatGateway(t *testing.T) {
	router := protocolTestRouter(t, func(ctx context.Context, req generation.SubmitRequest, emit func([]byte) error) (generation.SubmitResult, error) {
		if req.Skill == nil || req.TextSkillManifest == nil {
			t.Fatal("missing skill or receipt callback")
		}
		var trace skills.SkillTrace
		_, err := (skills.ManualStore{DB: receiptFixtureDB{}}).AssembleTextSystem(ctx, skills.StageRequest{
			Profile: req.Skill.Profile, Stage: req.Skill.Stage, AssetKind: req.Skill.AssetKind, OptionIDs: req.Skill.OptionIDs, Trace: &trace,
		})
		if err != nil {
			t.Fatalf("assemble %+v: %v", req.Skill, err)
		}
		req.TextSkillManifest(trace.ManifestHeaders())
		if err := emit([]byte("data: {\"object\":\"chat.completion.chunk\",\"choices\":[{\"index\":0,\"delta\":{\"content\":\"ok\"}}]}\n\n")); err != nil {
			t.Fatal(err)
		}
		if err := emit([]byte("data: [DONE]\n\n")); err != nil {
			t.Fatal(err)
		}
		return generation.SubmitResult{Status: "succeeded"}, nil
	})
	for _, skill := range []string{
		`{"stage":"entities","option_ids":["art.guofeng-3d"]}`,
		`{"stage":"asset_prompt","asset_kind":"scene","option_ids":["art.guofeng-3d"]}`,
	} {
		w := httptest.NewRecorder()
		router.ServeHTTP(w, protocolTestRequest("/v1/chat/completions", `{"model":"public-model","stream":true,"messages":[{"role":"user","content":"hi"}],"skill":`+skill+`}`))
		raw, err := base64.RawURLEncoding.DecodeString(w.Result().Header.Get("X-Skill-Manifest"))
		if err != nil || len(raw) == 0 || w.Code != 200 {
			t.Fatalf("missing receipt: %v status %d", err, w.Code)
		}
		digest := sha256.Sum256(raw)
		if w.Result().Header.Get("X-Skill-Manifest-Sha256") != hex.EncodeToString(digest[:]) {
			t.Fatal("receipt digest mismatch")
		}
		var manifest struct {
			ImageStyle map[string]struct {
				StyleTags    string `json:"style_tags_en"`
				AssetSurface string `json:"asset_surface"`
			} `json:"image_style"`
			PrimaryMedia map[string]string `json:"primary_media"`
		}
		if err := json.Unmarshal(raw, &manifest); err != nil {
			t.Fatal(err)
		}
		style, ok := manifest.ImageStyle["art.guofeng-3d"]
		if !ok || len(manifest.ImageStyle) != 1 || !strings.HasPrefix(style.StyleTags, "Guofeng 3D") ||
			style.AssetSurface != "stylized Chinese feature CG, sculpted volume, restrained material-specific highlights" ||
			len(manifest.PrimaryMedia) != 1 || manifest.PrimaryMedia["art.guofeng-3d"] != style.StyleTags {
			t.Fatal("receipt does not match selected art")
		}
	}
}

func TestChatSkillManifestIncludesProjectedManuals(t *testing.T) {
	router := protocolTestRouter(t, func(ctx context.Context, req generation.SubmitRequest, emit func([]byte) error) (generation.SubmitResult, error) {
		var trace skills.SkillTrace
		trace.EnableContextManifest()
		_, err := (skills.ManualStore{DB: receiptFixtureDB{}}).AssembleTextSystem(ctx, skills.StageRequest{
			Profile: req.Skill.Profile, Stage: req.Skill.Stage, OptionIDs: req.Skill.OptionIDs, Trace: &trace,
		})
		if err != nil {
			t.Fatal(err)
		}
		req.TextSkillManifest(trace.ManifestHeaders())
		if err := emit([]byte(`{"object":"chat.completion","choices":[{"message":{"role":"assistant","content":"ok"}}]}`)); err != nil {
			t.Fatal(err)
		}
		return generation.SubmitResult{Status: "succeeded"}, nil
	})
	w := httptest.NewRecorder()
	router.ServeHTTP(w, protocolTestRequest("/v1/chat/completions", `{"model":"public-model","messages":[{"role":"user","content":"hi"}],"skill":{"stage":"entities","option_ids":["art.guofeng-3d"]}}`))
	raw, err := base64.RawURLEncoding.DecodeString(w.Result().Header.Get("X-Skill-Manifest"))
	var manifest struct {
		Manuals map[string]string `json:"manuals"`
	}
	if w.Code != 200 || err != nil || json.Unmarshal(raw, &manifest) != nil {
		t.Fatalf("invalid manifest: status=%d error=%v", w.Code, err)
	}
	hash := sha256.Sum256([]byte("3D动画"))
	if manifest.Manuals["library/art/guofeng-3d/style"] != hex.EncodeToString(hash[:]) || manifest.Manuals["core/entity_character_design"] == "" {
		t.Fatal("manifest does not identify the projected manual bodies")
	}
}
