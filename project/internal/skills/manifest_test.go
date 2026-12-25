package skills

import (
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"strings"
	"testing"
)

func TestWailsManifestUsesAssembledArtRevision(t *testing.T) {
	const media = "stylized CG 3D render, 3D animated feature film"
	style := "---\r\nasset_medium: cg\r\nasset_surface: painted mineral texture\r\nstyle_tags_en: " + media + "\r\n---\r\n## 流派身份\r\nDesign"
	store := ManualStore{DB: &fakeManualDB{resultRows: [][]any{
		{"core/entity_character_design", "entity contract", "builtin", int64(2)},
		{"library/art/guofeng-3d/style", style, "builtin", int64(7)},
		{"library/art/ink-wash/style", style, "builtin", int64(3)},
	}}}
	var trace SkillTrace
	prompt, err := store.AssembleTextSystem(t.Context(), StageRequest{
		Profile: WailsRemoteProfile, Stage: "entities", OptionIDs: []string{"art.guofeng-3d"}, Trace: &trace,
	})
	if err != nil || !strings.Contains(prompt, media) {
		t.Fatalf("identity not injected: %v", err)
	}
	headers := trace.ManifestHeaders()
	data, err := base64.RawURLEncoding.DecodeString(headers["X-Skill-Manifest"])
	if err != nil {
		t.Fatal(err)
	}
	digest := sha256.Sum256(data)
	if headers["X-Skill-Manifest-Sha256"] != hex.EncodeToString(digest[:]) {
		t.Fatal("manifest digest mismatch")
	}
	var manifest struct {
		PrimaryMedia map[string]string            `json:"primary_media"`
		ImageStyle   map[string]imageStyleReceipt `json:"image_style"`
	}
	if json.Unmarshal(data, &manifest) != nil || len(manifest.PrimaryMedia) != 1 || manifest.PrimaryMedia["art.guofeng-3d"] != media {
		t.Fatal("manifest contains incorrect selections")
	}
	receiptStyle, ok := manifest.ImageStyle["art.guofeng-3d"]
	if !ok || len(manifest.ImageStyle) != 1 || receiptStyle.StyleTags != media || receiptStyle.AssetSurface != "painted mineral texture" {
		t.Fatal("manifest missing declared identity or surface")
	}
	found := false
	for _, ref := range trace.Manuals {
		if ref.Path == "library/art/guofeng-3d/style" && ref.Revision == 7 {
			found = true
		}
	}
	if !found {
		t.Fatal("assembled revision missing")
	}
}

func TestDeclaredSurfaceLanguage(t *testing.T) {
	for _, body := range []string{
		"asset_surface: outside frontmatter",
		"---\nasset_surface: missing closing delimiter",
		"---\nasset_surface: first\nasset_surface: second\n---",
		"---\nasset_surface:\nasset_surface: second\n---",
	} {
		if got := declaredSurfaceLanguage(body); got != "" {
			t.Fatalf("unexpected surface %q", got)
		}
	}
}

func TestPrimaryMediaIdentityRejectsIncompleteValues(t *testing.T) {
	for _, value := range []string{"3D动画", "short render", "【stylized CG 3D render, 3D animated feature film】", ""} {
		if got := primaryMediaIdentity("---\nstyle_tags_en: " + value + "\n---\nbody"); got != "" {
			t.Fatalf("accepted invalid identity %q", value)
		}
	}
	if headers := (&SkillTrace{}).ManifestHeaders(); headers != nil {
		t.Fatal("unexpected manifest without selected art")
	}
}

func TestAssetPromptManifestKeepsExistingAdapterSelection(t *testing.T) {
	const media = "stylized CG 3D render, 3D animated feature film"
	store := ManualStore{DB: &fakeManualDB{resultRows: [][]any{
		{"core/50_asset_prompt_adapter", "## 基础资产图通用保真\nselected rule\n## Other\nexcluded rule", "builtin", int64(1)},
		{"library/art/guofeng-3d/style", "---\nasset_medium: cg\nstyle_tags_en: " + media + "\n---\nstyle", "builtin", int64(4)},
	}}}
	var trace SkillTrace
	prompt, err := store.AssembleTextSystem(t.Context(), StageRequest{
		Profile: WailsRemoteProfile, Stage: "asset_prompt", AssetKind: "character",
		OptionIDs: []string{"art.guofeng-3d"}, Trace: &trace,
	})
	if err != nil || !strings.Contains(prompt, media) || !strings.Contains(prompt, "selected rule") ||
		strings.Contains(prompt, "excluded rule") || len(trace.ManifestHeaders()) != 2 {
		t.Fatalf("unexpected asset assembly: %v", err)
	}
}
