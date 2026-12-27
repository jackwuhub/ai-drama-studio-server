package skills

import (
	"encoding/base64"
	"encoding/json"
	"slices"
	"testing"
)

func TestStoryboardDraftRecognitionOnly(t *testing.T) {
	for _, tc := range []struct {
		name, story   string
		combat, array bool
		weapons       []string
	}{
		{"battle", "林俊然挥剑劈开水浪。半空中被木矛截住去路。五处阵眼接连亮起。林子辰没有放箭，拉开弓弦。", true, true, []string{"sword", "spear"}},
		{"props", "墙上挂着一把剑。一阵风吹过。她拉开弓弦，没有放箭。", false, false, nil},
		{"bow", "她朝空中放箭。", true, false, []string{"bow"}},
		{"unrelated", "墙上挂着一把剑。远处有人切开果子。", false, false, nil},
	} {
		t.Run(tc.name, func(t *testing.T) {
			trace := &SkillTrace{}
			trace.EnableContextManifest()
			out, err := (ManualStore{}).AssembleTextSystem(t.Context(), StageRequest{
				Profile: WailsRemoteProfile, Stage: "storyboard", Phase: "draft", StoryText: tc.story, BaseSystem: "existing", Trace: trace,
			})
			if err != nil || out != "existing" || len(trace.Manuals) != 0 {
				t.Fatalf("recognition changed assembly: %q, %v", out, err)
			}
			raw, err := base64.RawURLEncoding.DecodeString(trace.ManifestHeaders()["X-Skill-Manifest"])
			var receipt struct {
				Recognition SkillRecognition
				Manuals     map[string]string
			}
			if err != nil || json.Unmarshal(raw, &receipt) != nil || len(receipt.Manuals) != 0 {
				t.Fatalf("invalid recognition receipt: %s", raw)
			}
			got := receipt.Recognition
			if !got.Evaluated || got.CombatHint != tc.combat || got.FormationHint != tc.array || !slices.Equal(got.WeaponKinds, tc.weapons) {
				t.Fatalf("unexpected recognition: %+v", got)
			}
		})
	}
}
