package models

import (
	"encoding/json"
	"os"
	"strings"
	"testing"
	"time"

	"ai-drama-studio-server/internal/pricing"
)

func TestXiaoxiaoCompositeVideoCatalog(t *testing.T) {
	raw, err := os.ReadFile("testdata/xiaoxiao-composite-video.json")
	if err != nil {
		t.Fatal(err)
	}
	snapshot, err := ImportXiaoxiaoSnapshot(raw, XiaoxiaoCatalogScope, time.Now())
	if err != nil {
		t.Fatal(err)
	}
	evidence, err := ParseXiaoxiaoPriceEvidence(raw)
	if err != nil {
		t.Fatal(err)
	}
	const template = `{"schema_version":1,"operator_request_protocol":"openai_videos","capabilities":[{"id":"video_generation","adapter":"aicost_video","parameters":[{"name":"prompt","type":"text"}]}]}`
	const id = "95000000-0000-4000-8000-000000000001"
	for _, tc := range []struct {
		model, resolution, estimate, hold string
		seconds                           uint64
	}{
		{"muse-video-cdn", "720p", "0.124630", "0.124630", 5},
		{"muse-video-r2", "720p", "0.122210", "0.122210", 5},
		{"happywan-pro", "720p", "5.005000", "5.005000", 0},
		{"happywan-pro", "1080p", "9.438000", "9.438000", 0},
	} {
		t.Run(tc.model+"/"+tc.resolution, func(t *testing.T) {
			item := evidence[tc.model]
			if item.VideoContract == nil || item.Reason != "" || item.MatchIssue != "" {
				t.Fatalf("unmatched: %+v", item)
			}
			tariffs := xiaoxiaoCompositeVideoTariffs(item)
			var resolutions []string
			for res := range item.VideoContract.Resolutions {
				resolutions = append(resolutions, res)
			}
			rule, ok := xiaoxiaoCompositeReserveRule(tariffs, resolutions, "10")
			if !ok {
				t.Fatal("invalid tariffs")
			}
			source := PriceSource{ModelID: tc.model, Provider: "xiaoxiao", BillingMode: BillingXiaoxiaoStatement, XiaoxiaoStatementMarkup: "10", XiaoxiaoCatalogVideoTariffs: tariffs, Specification: snapshot.Models[tc.model]}
			candidate := activationCandidate{OfferingID: id, PriceID: id, UpstreamModel: tc.model, Capability: "video_generation", Scope: XiaoxiaoCatalogScope}
			a, err := prepareXiaoxiaoExecution(candidate, CurrentConfiguration{Specification: []byte(template)}, source, rule)
			if err != nil {
				t.Fatal(err)
			}
			a.Activation.ID = id
			contract, err := activationQuoteContract(a.Activation)
			if err != nil {
				t.Fatal(err)
			}
			// A published subset must freeze only the selected resolution rates.
			subsetTemplate := strings.Replace(template, `{"name":"prompt","type":"text"}`, `{"name":"resolution","type":"enum","options":["`+tc.resolution+`"]}`, 1)
			subsetRule, valid := xiaoxiaoCompositeReserveRule(tariffs, []string{tc.resolution}, "10")
			if !valid {
				t.Fatal("invalid subset")
			}
			subset, err := prepareXiaoxiaoExecution(candidate, CurrentConfiguration{Specification: []byte(subsetTemplate)}, source, subsetRule)
			if err != nil {
				t.Fatal(err)
			}
			subset.Activation.ID = id
			subsetContract, err := activationQuoteContract(subset.Activation)
			if err != nil || len(subsetContract.CatalogVideoTariffs) != 1 {
				t.Fatalf("invalid subset contract: %+v %v", subsetContract, err)
			}
			params := map[string]any{"resolution": tc.resolution}
			if tc.seconds > 0 {
				params["count"] = tc.seconds
			}
			body, _ := json.Marshal(params)
			estimate := xiaoxiaoQuoteCatalogEstimate(contract, body, tc.seconds)
			if estimate != tc.estimate {
				t.Fatalf("estimate %s", estimate)
			}
			usage := pricing.Usage{Seconds: tc.seconds}
			if rule.Unit == pricing.Request {
				usage.Requests = 1
			}
			hold, err := pricing.MediaReservation(contract, a.Activation.Price, body, usage, usage)
			if err != nil || hold.String() != tc.hold {
				t.Fatalf("hold %s %v", hold, err)
			}
		})
	}
}
