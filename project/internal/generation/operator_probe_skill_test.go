package generation

import (
	"encoding/json"
	"errors"
	"slices"
	"strings"
	"testing"
	"time"

	"ai-drama-studio-server/internal/skills"
	"ai-drama-studio-server/internal/textstream"
	"github.com/jackc/pgx/v5"
)

func TestOperatorSkillSavedPlanUsesFormalSelectionAndNativeRoles(t *testing.T) {
	const model = "mock-model"
	const private = "private-vetted-stage-manual"
	for _, tc := range []struct{ mode, field string }{
		{"text_chat", "messages"}, {"text_responses", "input"},
		{"text_claude", "system"}, {"text_gemini", "systemInstruction"},
	} {
		t.Run(tc.mode, func(t *testing.T) {
			c := configuredProbePreset(tc.mode)
			template, _ := json.Marshal(configuredProbeTemplate(model, c))
			manuals := &storeTx{t: t, steps: []storeStep{
				{sql: "workbench_builtin_skill_metadata", row: storeRow{err: pgx.ErrNoRows}, queryArgs: func(a []any) {
					if len(a) != 1 || a[0] != "story.wuxia" {
						t.Fatal("did not use the supplied formal option ID")
					}
				}},
				rowStep("skill_manual_documents", "library/story/wuxia/narrative", private, "override", int64(3)),
			}}
			s := &Service{DB: rawMediaMockDB{tx: &storeTx{Tx: rawMediaLookupTx{}, t: t, steps: []storeStep{
				rowStep("model_capability_template_versions", int64(9), template),
				rowStep("WHERE model_id=$1 AND (offering_id=o.id OR offering_id IS NULL)", "text", int64(0), []byte(nil), (*time.Time)(nil)),
				rowStep("o.upstream_model_id", model, PrimaryCredentialScope, "published", "text"),
			}}}, Manuals: &skills.ManualStore{DB: manuals}, Exits: map[string]UpstreamClients{PrimaryCredentialScope: {Text: &textstream.Client{}}}}
			plan, err := s.PlanConfiguredProbe(t.Context(), model, "", tc.mode, ConfiguredProbeInput{
				TemplateVersion: 9, Skill: &OperatorProbeSkill{Stage: "outline", OptionIDs: []string{"story.wuxia"}},
				Parameters: map[string]json.RawMessage{"prompt": json.RawMessage(`"story input"`)},
			})
			if err != nil || len(manuals.steps) != 0 || plan.Prompt != "" || plan.prepared.savedRevision == nil || plan.prepared.savedRevision.version != 9 {
				t.Fatalf("invalid Skill diagnostic plan: %v", err)
			}
			if !strings.Contains(string(plan.prepared.body[tc.field]), private) || !strings.Contains(string(plan.prepared.payload), "story input") {
				t.Fatal("private system text or public input is missing from native request")
			}
		})
	}
}

func TestOperatorSkillMediaCompositionAndIncompatibleModes(t *testing.T) {
	store := skills.ManualStore{DB: &storeTx{t: t, steps: []storeStep{
		rowStep("skill_manual_documents", "core/50_asset_prompt_adapter", "private-image-manual", "override", int64(3)),
	}}}
	input := OperatorProbeSkill{Stage: "asset_prompt", AssetKind: "scene"}
	for _, selection := range []struct{ mode, prompt string }{{"video_upscale", "image input"}, {"video_generation", "image input"}, {"image_edit", " "}} {
		if _, err := resolveOperatorProbeSkill(t.Context(), store, selection.mode, selection.prompt, input); !errors.Is(err, ErrOperatorProbeSkill) {
			t.Fatalf("incompatible Skill accepted: %v", err)
		}
	}
	if got, err := resolveOperatorProbeSkill(t.Context(), store, "image_generation", "image input", input); err != nil || !strings.Contains(got, "private-image-manual") || !strings.Contains(got, "image input") {
		t.Fatalf("media composition failed: %v", err)
	}
	service := &Service{Manuals: &store}
	result, err := service.ConfiguredProbeSkillOptions(t.Context(), "video_generation", "")
	if err != nil || !slices.EqualFunc(result.Stages, []string{"video_prompt"}, func(item skills.WailsStage, id string) bool { return item.ID == id }) {
		t.Fatalf("incorrect compatible stages: %#v %v", result, err)
	}
}
