package generation

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"

	"ai-drama-studio-server/internal/aicost"
	"ai-drama-studio-server/internal/modeltemplate"
	"ai-drama-studio-server/internal/tempassets"
)

type candidateVisibility func(context.Context) ([]string, error)

func (v candidateVisibility) FetchModelIDs(ctx context.Context) ([]string, error) { return v(ctx) }

type candidateProbeMedia struct {
	MediaUpstream
	create func(json.RawMessage) (aicost.ImageResult, error)
}

func (m candidateProbeMedia) CreateImage(_ context.Context, raw json.RawMessage) (aicost.ImageResult, error) {
	return m.create(raw)
}

func TestConfiguredCandidateProbeUsesExactVisibleModelAndSelectedScope(t *testing.T) {
	model := "vendor/" + strings.Repeat("m", 165)
	const scope, mode = "channel:sandbox", "image_generation"
	checks, posts := 0, 0
	media := candidateProbeMedia{create: func(raw json.RawMessage) (aicost.ImageResult, error) {
		posts++
		var body map[string]json.RawMessage
		var wireModel string
		if checks != 1 || json.Unmarshal(raw, &body) != nil || json.Unmarshal(body["model"], &wireModel) != nil || wireModel != model {
			t.Fatalf("visibility or exact dispatch identity mismatch: checks=%d model=%q", checks, wireModel)
		}
		return aicost.ImageResult{}, aicost.ErrTransport
	}}
	s := &Service{Exits: map[string]UpstreamClients{
		scope: {Media: media, Visibility: candidateVisibility(func(context.Context) ([]string, error) {
			checks++
			return []string{model}, nil
		})},
		PrimaryCredentialScope: {Visibility: candidateVisibility(func(context.Context) ([]string, error) {
			t.Fatal("custom channel used primary credential")
			return nil, nil
		})},
	}}
	tmpl := configuredProbeTemplate(model, configuredProbePreset(mode))
	input := ConfiguredProbeInput{CandidateChannel: "sandbox", Template: &tmpl, Parameters: map[string]json.RawMessage{"prompt": json.RawMessage(`"fixture"`)}}
	plan, err := s.PlanConfiguredProbe(t.Context(), model, "", mode, input)
	if err != nil || checks != 1 || posts != 0 || plan.prepared == nil {
		t.Fatalf("candidate plan: %+v, checks=%d, posts=%d, error=%v", plan, checks, posts, err)
	}
	if tmpl.ModelID != model ||
		plan.RecordsConnectivity || plan.prepared.connectivity != nil || plan.prepared.configuredEvidence != nil ||
		plan.Observation() == nil || plan.Observation().Scope != scope || plan.Observation().Model != model ||
		plan.Route == nil || plan.Route.Path != "/v1/images/generations" {
		t.Fatalf("candidate scope or evidence mismatch: %+v", plan)
	}
	var status string
	s.RunOperatorProbe(t.Context(), plan, func(u OperatorProbeUpdate) { status = u.Stage })
	s.RunOperatorProbe(t.Context(), plan, func(u OperatorProbeUpdate) { t.Fatalf("candidate restarted: %+v", u) })
	if posts != 1 || status != "submit_unknown" {
		t.Fatalf("posts=%d, status=%s", posts, status)
	}
}

func TestConfiguredCandidateProbeFailsClosed(t *testing.T) {
	const model, mode = "fixture-image", "image_generation"
	for _, tc := range []struct {
		name, channel string
		visible       []string
		visibilityErr error
		modify        func(*ConfiguredProbeInput)
		want          error
		checks        int
	}{
		{"wrong case", "aicost", []string{"Fixture-image"}, nil, nil, ErrOperatorProbeModelInvisible, 1},
		{"visibility failure", "aicost", nil, errors.New("upstream failure"), nil, ErrOperatorProbeVisibilityUnavailable, 1},
		{"unconfigured slug", "removed", nil, nil, nil, ErrOperatorProbeChannel, 0},
		{"scope instead of channel", "primary-token", nil, nil, nil, ErrOperatorProbeChannel, 0},
		{"custom scope instead of channel", "channel:sandbox", nil, nil, nil, ErrOperatorProbeChannel, 0},
		{"reserved discovery exit", "image", nil, nil, nil, ErrOperatorProbeChannel, 0},
		{"discovery exit label", "aicost-image", nil, nil, nil, ErrOperatorProbeChannel, 0},
		{"arbitrary endpoint", "https://example.test", nil, nil, nil, ErrOperatorProbeChannel, 0},
		{"saved version", "aicost", nil, nil, func(in *ConfiguredProbeInput) { in.Template = nil; in.TemplateVersion = 2 }, ErrOperatorProbeInput, 0},
		{"invalid payload", "aicost", nil, nil, func(in *ConfiguredProbeInput) { delete(in.Parameters, "prompt") }, modeltemplate.ErrInvalid, 0},
		{"mixed template", "aicost", nil, nil, func(in *ConfiguredProbeInput) {
			in.Template.Capabilities = append(in.Template.Capabilities, configuredProbePreset("text_chat"))
		}, modeltemplate.ErrInvalid, 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			checks := 0
			clients := UpstreamClients{Media: recoveryReadOnlyMedia{}, Visibility: candidateVisibility(func(context.Context) ([]string, error) {
				checks++
				return tc.visible, tc.visibilityErr
			})}
			s := &Service{Exits: map[string]UpstreamClients{PrimaryCredentialScope: clients, "channel:sandbox": clients}}
			tmpl := configuredProbeTemplate(model, configuredProbePreset(mode))
			input := ConfiguredProbeInput{CandidateChannel: tc.channel, Template: &tmpl, Parameters: map[string]json.RawMessage{"prompt": json.RawMessage(`"fixture"`)}}
			if tc.modify != nil {
				tc.modify(&input)
			}
			plan, err := s.PlanConfiguredProbe(t.Context(), model, "", mode, input)
			if !errors.Is(err, tc.want) || checks != tc.checks || plan.prepared != nil {
				t.Fatalf("got plan=%+v checks=%d err=%v; want checks=%d error=%v", plan, checks, err, tc.checks, tc.want)
			}
		})
	}
}

func TestConfiguredCandidateProbeBindsPrivateTemporarySource(t *testing.T) {
	const model, operator = "new-channel-image", "11111111-1111-4111-8111-111111111111"
	s := &Service{TemporaryAssets: &tempassets.Store{}, Exits: map[string]UpstreamClients{
		PrimaryCredentialScope: {Media: recoveryReadOnlyMedia{}, Visibility: candidateVisibility(func(context.Context) ([]string, error) {
			return []string{model}, nil
		})},
	}}
	c := configuredProbePreset("image_generation")
	c.MediaInputTransport = "url"
	c.Inputs = []modeltemplate.MediaInput{{Name: "images", Label: "参考图片", MaxCount: 1, MaxBytes: 8 << 20, MIMETypes: []string{"image/png"}}}
	tmpl := configuredProbeTemplate(model, c)
	plan, err := s.PlanConfiguredProbe(t.Context(), model, "", "image_edit", ConfiguredProbeInput{CandidateChannel: "aicost", Template: &tmpl,
		Parameters: map[string]json.RawMessage{"prompt": json.RawMessage(`"fixture"`)}, Files: map[string][][]byte{"images": {configuredProbePNG(t)}}})
	if err != nil || plan.prepared == nil || !plan.ReferenceImage || plan.prepared.sourceOwner != "" || plan.Route == nil || plan.Route.Path != "/v1/images/edits" {
		t.Fatalf("image projection: %+v error=%v", plan, err)
	}
	const badReceipt = "another operator's source"
	if err := s.BindConfiguredProbeSource(plan, operator, badReceipt); !errors.Is(err, ErrOperatorProbeSource) {
		t.Fatalf("invalid receipt bound a source: %v", err)
	}
	receipt := strings.Repeat("a", 64)
	if err := s.BindConfiguredProbeSource(plan, operator, receipt); err != nil || plan.prepared.sourceOwner != operator || plan.prepared.sourceReceipt != receipt {
		t.Fatalf("did not scope temporary source to operator receipt: %v", err)
	}
}
