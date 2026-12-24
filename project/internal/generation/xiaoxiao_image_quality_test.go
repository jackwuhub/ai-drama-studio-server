package generation

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"reflect"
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

func TestXiaoxiaoCandidateImageQualityRequiresExactCatalogAndSingleOutput(t *testing.T) {
	for _, tc := range []struct {
		name, evidence, input string
		valid                 bool
	}{
		{"configured selection", xiaoxiaoQualityCatalog, `{"prompt":"fixture","quality":"standard"}`, true},
		{"configured default", xiaoxiaoQualityCatalog, `{"prompt":"fixture"}`, true},
		{"not in catalog", xiaoxiaoQualityCatalog, `{"prompt":"fixture","quality":"medium"}`, false},
		{"no exact row", `null`, `{"prompt":"fixture","quality":"standard"}`, false},
		{"multiple outputs", xiaoxiaoQualityCatalog, `{"prompt":"fixture","quality":"standard","count":2}`, false},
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
			row := rowStep("WITH latest AS", json.RawMessage(tc.evidence))
			row.queryArgs = func(args []any) {
				if !reflect.DeepEqual(args, []any{models.XiaoxiaoCatalogScope, xiaoxiaoQualityModel, models.ManualCatalogVersion}) {
					t.Fatalf("wrong identity for catalog lookup: %v", args)
				}
			}
			tx := &storeTx{t: t, steps: []storeStep{row}}
			s := &Service{DB: rawMediaMockDB{tx: rawMediaLookupTx{tx}}, Exits: map[string]UpstreamClients{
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
			if len(tx.steps) != 0 {
				t.Fatal("catalog was not checked")
			}
			if tc.valid {
				if err != nil || checks != 1 || !rawStringIn(plan.prepared.body["quality"], "standard") || string(plan.prepared.body["n"]) != "1" {
					t.Fatalf("invalid diagnostic plan %+v (visibility checked %d times): %v", plan, checks, err)
				}
			} else if !errors.Is(err, modeltemplate.ErrInvalid) || checks != 0 || plan.prepared != nil {
				t.Fatalf("unexpected diagnostic plan %+v (visibility checked %d times): %v", plan, checks, err)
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
