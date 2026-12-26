package skills

import (
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"strings"
	"testing"

	"github.com/jackc/pgx/v5"
)

func TestContextManualsUsePublishedDocumentsAndReceipt(t *testing.T) {
	const first = "core/40_storyboard_director"
	const second = "library/story/wuxia/narrative"
	db := &fakeManualDB{rows: []fakeManualRow{
		{values: []any{first, " first body\n", "builtin", int64(2), "core", "Director", []string{"storyboard"}}},
		{values: []any{second, "second body", "override", int64(3), "story", "Wuxia", []string{"storyboard"}}},
		{values: []any{first, " first body\n", "builtin", int64(2), "core", "Director", []string{"storyboard"}}},
	}}
	trace := &SkillTrace{}
	trace.EnableContextManifest()
	prompt, err := (ManualStore{DB: db}).ContextManuals(context.Background(), "storyboard", []string{first + ".md", second, first}, trace)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Count(prompt, "first body") != 1 || strings.Index(prompt, "first body") > strings.Index(prompt, "second body") || len(trace.Manuals) != 2 {
		t.Fatalf("unexpected assembly %q %+v", prompt, trace.Manuals)
	}
	if db.args[0][0] != first || db.args[1][0] != second {
		t.Fatalf("noncanonical lookup: %v", db.args)
	}
	headers := trace.ManifestHeaders()
	raw, err := base64.RawURLEncoding.DecodeString(headers["X-Skill-Manifest"])
	if err != nil {
		t.Fatal(err)
	}
	sum := sha256.Sum256(raw)
	if headers["X-Skill-Manifest-Sha256"] != hex.EncodeToString(sum[:]) {
		t.Fatal("invalid manifest checksum")
	}
	var manifest struct {
		Manuals map[string]string `json:"manuals"`
	}
	if err := json.Unmarshal(raw, &manifest); err != nil {
		t.Fatal(err)
	}
	bodySum := sha256.Sum256([]byte(" first body\n"))
	if manifest.Manuals[first+".md"] != hex.EncodeToString(bodySum[:]) || len(manifest.Manuals) < 2 {
		t.Fatalf("invalid receipt: %s", raw)
	}
}

func TestContextManualsRejectUnavailableAndWrongStage(t *testing.T) {
	const path = "core/40_storyboard_director"
	for _, tc := range []struct {
		name, path, stage string
		rows              []fakeManualRow
		want              error
	}{
		{"traversal", "../secret", "storyboard", nil, ErrInvalidManual},
		{"unknown stage", path, "unknown", nil, ErrInvalidManual},
		{"missing", path, "storyboard", []fakeManualRow{{err: pgx.ErrNoRows}}, ErrManualMissing},
		{"wrong stage", path, "script", []fakeManualRow{{values: []any{path, "body", "builtin", int64(1), "core", "title", []string{"storyboard"}}}}, ErrWailsOptionUnavailable},
	} {
		t.Run(tc.name, func(t *testing.T) {
			_, err := (ManualStore{DB: &fakeManualDB{rows: tc.rows}}).ContextManuals(context.Background(), tc.stage, []string{tc.path}, &SkillTrace{})
			if !errors.Is(err, tc.want) {
				t.Fatalf("got %v want %v", err, tc.want)
			}
		})
	}
}

func TestContextManualArtReceipt(t *testing.T) {
	const path = "library/art/guofeng-3d/style"
	const identity = "Chinese stylized 3D animation film rendering with painterly materials"
	body := "---\nstyle_tags_en: " + identity + "\nasset_surface: painterly\n---\nart manual"
	db := &fakeManualDB{rows: []fakeManualRow{{values: []any{path, body, "builtin", int64(1), "image", "art", []string{}}}}}
	trace := &SkillTrace{}
	trace.EnableContextManifest()
	prompt, err := (ManualStore{DB: db}).ContextManuals(t.Context(), "entities", []string{path}, trace)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(prompt, identity) || trace.primaryMedia["art.guofeng-3d"] != identity || trace.surfaceLanguage["art.guofeng-3d"] != "painterly" {
		t.Fatalf("art receipt missing: %+v", trace)
	}
}
