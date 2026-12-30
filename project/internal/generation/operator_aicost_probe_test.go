package generation

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"testing"

	"ai-drama-studio-server/internal/aicost"
	"ai-drama-studio-server/internal/models"
)

func TestAICostSavedOfferingProbeUsesBoundUpstream(t *testing.T) {
	const offering = "mdl-example"
	makeService := func() *Service {
		return &Service{AICostEnabled: true, DB: rawMediaMockDB{tx: &storeTx{Tx: rawMediaLookupTx{}, t: t, steps: []storeStep{
			{sql: "o.upstream_model_id", row: storeRow{values: []any{"shared-image", models.AICostCatalogScope, "draft", "image_generation"}}},
		}}}, Exits: map[string]UpstreamClients{models.AICostCatalogScope: {Media: recoveryReadOnlyMedia{}}}}
	}
	tmpl := configuredProbeTemplate(offering, configuredProbePreset("image_generation"))
	tmpl.PlatformOwned = true
	input := ConfiguredProbeInput{Template: &tmpl, Parameters: map[string]json.RawMessage{"prompt": json.RawMessage(`"fixture"`)}}
	plan, err := makeService().PlanConfiguredProbe(t.Context(), offering, "", "image_generation", input)
	if err != nil || plan.prepared == nil || plan.prepared.target.Scope != models.AICostCatalogScope || plan.prepared.target.Model != "shared-image" {
		t.Fatalf("incorrect bound plan: %v", err)
	}
	tmpl.PlatformOwned = false
	if _, err := makeService().PlanConfiguredProbe(t.Context(), offering, "", "image_generation", input); !errors.Is(err, ErrOperatorProbeInput) {
		t.Fatalf("unowned template accepted: %v", err)
	}
}

func TestAICostCandidateProbeBindsOnlyEnabledVisibleChannel(t *testing.T) {
	client, err := aicost.NewClient("offline-fixture", func(http.RoundTripper) http.RoundTripper {
		return xiaoxiaoProbeTransport(func(*http.Request) (*http.Response, error) {
			t.Fatal("planning must not submit a generation")
			return nil, nil
		})
	})
	if err != nil {
		t.Fatal(err)
	}
	const model = "shared-image"
	tmpl := configuredProbeTemplate(model, configuredProbePreset("image_generation"))
	tmpl.PlatformOwned = true
	checks := 0
	s := &Service{AICostEnabled: true, Exits: map[string]UpstreamClients{
		models.AICostCatalogScope: {Media: client, Visibility: candidateVisibility(func(context.Context) ([]string, error) {
			checks++
			return []string{model}, nil
		})},
	}}
	input := ConfiguredProbeInput{CandidateChannel: "aicost", Template: &tmpl, Parameters: rawMediaObject(t, `{"prompt":"fixture"}`)}
	plan, err := s.PlanConfiguredProbe(t.Context(), model, "", "image_generation", input)
	if err != nil || plan.prepared == nil || plan.prepared.target.Scope != models.AICostCatalogScope || plan.prepared.target.Model != model || checks != 1 {
		t.Fatalf("incorrect AICost plan: %v, visibility checks %d", err, checks)
	}
	s.AICostEnabled = false
	if _, err := s.PlanConfiguredProbe(t.Context(), model, "", "image_generation", input); !errors.Is(err, ErrOperatorProbeChannel) {
		t.Fatalf("disabled runtime accepted: %v", err)
	}
	s.AICostEnabled = true
	tmpl.PlatformOwned = false
	if _, err := s.PlanConfiguredProbe(t.Context(), model, "", "image_generation", input); !errors.Is(err, ErrOperatorProbeInput) {
		t.Fatalf("unowned template accepted: %v", err)
	}
	tmpl.PlatformOwned = true
	input.CandidateChannel = "channel:aicost"
	if _, err := s.PlanConfiguredProbe(t.Context(), model, "", "image_generation", input); !errors.Is(err, ErrOperatorProbeChannel) {
		t.Fatalf("raw scope accepted: %v", err)
	}
	input.CandidateChannel = "aicost"
	s.Exits[models.AICostCatalogScope] = UpstreamClients{Media: client, Visibility: candidateVisibility(func(context.Context) ([]string, error) { return nil, nil })}
	if _, err := s.PlanConfiguredProbe(t.Context(), model, "", "image_generation", input); !errors.Is(err, ErrOperatorProbeModelInvisible) {
		t.Fatalf("invisible model accepted: %v", err)
	}
}
