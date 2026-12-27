package generation

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"testing"

	"ai-drama-studio-server/internal/models"
	"ai-drama-studio-server/internal/modeltemplate"
	"ai-drama-studio-server/internal/pricing"
	"ai-drama-studio-server/internal/xiaoxiao"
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

func TestXiaoxiaoDispatchQualityUsesFrozenCatalogBoundValues(t *testing.T) {
	for _, tc := range []struct {
		name, spec, body, want string
		badContract, badBody   bool
	}{
		{"explicit", `{"values":["high"]}`, `{"quality":"high"}`, `"high"`, false, false},
		{"default", `{"values":["high"],"optional":true,"default":"high"}`, `{}`, `"high"`, false, false},
		{"optional omitted", `{"values":["high"],"optional":true}`, `{}`, "", false, false},
		{"required omitted", `{"values":["high"]}`, `{}`, "", false, true},
		{"catalog value not enabled", `{"values":["high"]}`, `{"quality":"standard"}`, "", false, true},
		{"unapproved frozen value", `{"values":["high","medium"]}`, `{}`, "", true, false},
		{"null frozen spec", `null`, `{}`, "", true, false},
		{"unconfigured", ``, `{"quality":"high"}`, "", false, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			parameters := ""
			if tc.spec != "" {
				parameters = `"quality":` + tc.spec
			}
			d := dispatchRecord{Scope: models.XiaoxiaoCatalogScope, Capability: "image_generation", Model: xiaoxiaoQualityModel,
				BillingMode: models.BillingResponseUsage, Catalog: json.RawMessage(xiaoxiaoQualityCatalog),
				Constraints: json.RawMessage(`{"result_hosts":["api.xiaoxiao.lat"],"quote_contract":{"parameters":{` + parameters + `}}}`)}
			contract, _, err := readContract(d)
			if tc.badContract {
				if !errors.Is(err, ErrAdmission) {
					t.Fatalf("expected dispatch contract rejection: %v", err)
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			body := rawMediaObject(t, tc.body)
			err = bindXiaoxiaoImageQuality(body, contract.xiaoxiaoImageQuality)
			if tc.badBody {
				if !errors.Is(err, ErrStoreInput) {
					t.Fatalf("expected dispatch request rejection: %v", err)
				}
				return
			}
			if err != nil || string(body["quality"]) != tc.want {
				t.Fatalf("bound quality %s: %v", body["quality"], err)
			}
		})
	}
	for _, fallback := range []string{"", "high"} {
		params := map[string]pricing.ParameterSpec{"quality": {Values: []string{"high"}, Optional: true, Default: fallback}}
		normalized, err := normalizeRawMediaQuoteParameters("image_generation", json.RawMessage(`{}`), params, true)
		if err != nil || (rawMediaObject(t, string(normalized))["quality"] != nil) != (fallback != "") {
			t.Fatalf("raw quote guessed or lost quality default: %s %v", normalized, err)
		}
	}
}
