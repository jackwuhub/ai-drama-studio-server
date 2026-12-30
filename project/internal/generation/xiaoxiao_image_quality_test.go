package generation

import (
	"context"
	"encoding/json"

	"net/http"
	"testing"

	"ai-drama-studio-server/internal/models"
	"ai-drama-studio-server/internal/modeltemplate"

	"ai-drama-studio-server/internal/xiaoxiao"
	xiao "ai-drama-studio-server/internal/xiaoxiao/contract"
)

const xiaoxiaoQualityModel = "gpt-image-2.6"
const xiaoxiaoQualityCatalog = `{"model_name":"gpt-image-2.6","catalog_provider":"xiaoxiao","catalog_category":"image","endpoint":"/v1/images/generations · /v1/images/edits","xiaoxiao_execution_basis":"image_sync_single:per_request","parameters":{"model":"gpt-image-2.6","quality":"high / standard"}}`

type candidateVisibility func(context.Context) ([]string, error)

func (f candidateVisibility) FetchModelIDs(ctx context.Context) ([]string, error) { return f(ctx) }

func TestXiaoxiaoCandidateImageQualityUsesOperatorConfiguration(t *testing.T) {
	for _, tc := range []struct {
		name, input, quality, count string
	}{
		{"selected", `{"prompt":"fixture","quality":"standard"}`, "standard", ""},
		{"default", `{"prompt":"fixture"}`, "standard", ""},
		{"not in catalog", `{"prompt":"fixture","quality":"medium"}`, "medium", ""},
		{"multiple outputs", `{"prompt":"fixture","quality":"standard","count":2}`, "standard", "2"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			client, err := xiaoxiao.NewClient("fixture-token", func(http.RoundTripper) http.RoundTripper {
				return xiaoxiaoProbeTransport(func(r *http.Request) (*http.Response, error) {
					t.Fatal("planning must not dispatch")
					return nil, nil
				})
			})
			if err != nil {
				t.Fatal(err)
			}
			checks := 0
			s := &Service{Exits: map[string]UpstreamClients{
				models.XiaoxiaoCatalogScope: {Media: client, Visibility: candidateVisibility(func(context.Context) ([]string, error) {
					checks++
					return []string{xiaoxiaoQualityModel}, nil
				})},
			}}
			c := configuredProbePreset("image_generation")
			c.Parameters = append(c.Parameters, modeltemplate.Field{Name: "quality", Label: "质量", Type: "enum", Options: []string{"standard", "medium"}, Default: json.RawMessage(`"standard"`)},
				modeltemplate.Field{Name: "count", Label: "数量", Type: "integer"})
			tmpl := configuredProbeTemplate(xiaoxiaoQualityModel, c)
			plan, err := s.PlanConfiguredProbe(t.Context(), xiaoxiaoQualityModel, "", c.ID, ConfiguredProbeInput{
				CandidateChannel: "xiaoxiao", Template: &tmpl, Parameters: rawMediaObject(t, tc.input),
			})
			if err != nil || checks != 1 || plan.prepared == nil || !rawStringIn(plan.prepared.body["quality"], tc.quality) ||
				tc.count != "" && string(plan.prepared.body["n"]) != tc.count {
				t.Fatalf("invalid configured plan %+v (visibility checks %d): %v", plan, checks, err)
			}
		})
	}
}

func TestImageOptionsUseConfiguredValuesWithoutCatalogMatching(t *testing.T) {
	fields := rawMediaObject(t, `{"model":"fixture","prompt":"draw","quality":"custom","n":1}`)
	for _, generation := range []bool{true, false} {
		out, ok := xiao.NormalizeImageRequest(fields, generation, 1)
		if !ok || string(out["quality"]) != `"custom"` {
			t.Fatalf("configured option was changed or rejected: %s", out["quality"])
		}
	}
	delete(fields, "quality")
	out, ok := xiao.NormalizeImageRequest(fields, true, 1)
	if !ok || out["quality"] != nil {
		t.Fatal("unconfigured quality must remain absent")
	}
}
