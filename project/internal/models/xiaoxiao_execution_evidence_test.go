package models

import (
	"bytes"
	"encoding/json"
	"fmt"
	"os"
	"slices"
	"testing"
	"time"

	"ai-drama-studio-server/internal/pricing"
)

func TestXiaoxiaoGenericExecutionEvidence(t *testing.T) {
	const chat = `{"id":"glm-5.4","category":"chat","endpoint":"/v1/chat/completions","billing_mode":"ratio","pricing_cny":"输入¥0.884/M · 输出¥3.094/M","parameters":{"model":"glm-5.4","messages":"必填","stream":"true / false","max_tokens":"整数","temperature":"0-2"}}`
	const image = `{"id":"gpt-image-2.5","category":"image","endpoint":"/v1/images/generations","billing_mode":"per_request","pricing_cny":"¥0.00439/次","parameters":{"model":"gpt-image-2.5","prompt":"必填","n":"1-4","response_format":"url / b64_json","size":"1024x1024 / 1536x1024"}}`
	importRow := func(model, source string) json.RawMessage {
		t.Helper()
		snapshot, err := ImportXiaoxiaoSnapshot([]byte(`{"currency":"CNY","count":1,"data":[`+source+`]}`), XiaoxiaoCatalogScope, time.Now())
		if err != nil || snapshot.Models[model] == nil {
			t.Fatalf("missing verified catalog row: %v", err)
		}
		return snapshot.Models[model]
	}
	for _, tc := range []struct {
		name, model, capability, source, protocol string
	}{
		{"ordinary chat", "glm-5.4", "text", chat, "openai_chat"},
		{"ordinary image", "gpt-image-2.5", "image_generation", image, "openai_images"},
		{"tiered chat", "glm-5.4", "text", replaceEvidence(chat, `"ratio"`, `"tiered_expr"`), ""},
		{"stream-only", "glm-5.4", "text", replaceEvidence(chat, `"true / false"`, `"true"`), ""},
		{"not chat endpoint", "glm-5.4", "text", replaceEvidence(chat, `/v1/chat/completions`, `/v1/responses`), ""},
		{"wrong model parameter", "glm-5.4", "text", replaceEvidence(chat, `"model":"glm-5.4"`, `"model":"different"`), ""},
		{"variable image price", "gpt-image-2.5", "image_generation", replaceEvidence(image, `¥0.00439/次`, `¥0.00439/次（仅 4K）`), ""},
		{"always four images", "gpt-image-2.5", "image_generation", replaceEvidence(image, `"billing_mode"`, `"description":"每次生成固定返回 4 张候选图","billing_mode"`), "openai_images"},
		{"missing fee", "gpt-image-2.5", "image_generation", replaceEvidence(image, `"¥0.00439/次"`, `null`), ""},
		{"not image edit", "gpt-image-2.5", "image_edit", image, ""},
		{"no generic video", "magi-2", "video_generation", `{"id":"magi-2","category":"video","endpoint":"/v1/videos","pricing_cny":"¥4/次（1080P · 4–28s 同价）"}`, ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			raw := importRow(tc.model, tc.source)
			if protocol := XiaoxiaoExecutionProtocol(tc.model, tc.capability, raw); protocol != tc.protocol {
				t.Fatalf("protocol = %q, want %q", protocol, tc.protocol)
			}
			if protocol := XiaoxiaoExecutionProtocol("different-model", tc.capability, raw); protocol != "" {
				t.Fatal("unbound model accepted")
			}
			if reserve := XiaoxiaoConfirmedImageReservation(tc.model, tc.capability, raw); reserve != (tc.name == "ordinary image" || tc.name == "always four images") {
				t.Fatalf("image reservation allowed on unconfirmed route: %v", reserve)
			}
		})
	}
	raw := importRow("gpt-image-2.5", image)
	combined := importRow("gpt-image-2.5", replaceEvidence(image, `/v1/images/generations`, `/v1/images/generations · /v1/images/edits`))
	if !XiaoxiaoConfirmedImageReservation("gpt-image-2.5", "image_generation", combined) || XiaoxiaoConfirmedImageReservation("gpt-image-2.5", "image_edit", combined) {
		t.Fatal("generation and edit must not share an unproven tariff")
	}
	if XiaoxiaoConfirmedImageReservation("different-model", "image_generation", raw) {
		t.Fatal("image tariff was not bound to exact model")
	}
	changed := importRow("gpt-image-2.5", replaceEvidence(image, "0.00439", "1.25"))
	if !bytes.Equal(raw, changed) || bytes.Contains(raw, []byte("0.00439")) {
		t.Fatal("structured price alone changed the parameter receipt")
	}
	otherBasis := importRow("gpt-image-2.5", replaceEvidence(image, `"billing_mode"`, `"description":"¥0.00439/张","billing_mode"`))
	if !bytes.Contains(otherBasis, []byte(xiaoxiaoExecutionImage+XiaoxiaoBasisSingleOutputImage)) {
		t.Fatal("per-output image evidence did not remain distinct")
	}
	const id = "95000000-0000-4000-8000-000000000001"
	c := activationCandidate{OfferingID: id, PriceID: id, Scope: XiaoxiaoCatalogScope, UpstreamModel: "gpt-image-2.5", Capability: "image_generation"}
	source := PriceSource{ModelID: c.UpstreamModel, Provider: xiaoxiaoPriceProvider, BillingMode: BillingResponseUsage, Specification: raw}
	for _, size := range []string{"1536x1024", "2048x2048"} {
		next := CurrentConfiguration{Revision: 8, Specification: []byte(fmt.Sprintf(`{"schema_version":1,"operator_request_protocol":"openai_images","capabilities":[{"id":"image_generation","adapter":"openai_image","parameters":[{"name":"size","type":"enum","options":[%q]}]}]}`, size))}
		p, err := prepareXiaoxiaoExecution(c, next, source, pricing.Rule{Unit: pricing.Request, PerRequest: "2.5"})
		if (err == nil) != (size == "1536x1024") || err == nil && p.Activation.MaxPoints != "2.500000" {
			t.Fatalf("unexpected projection for %s: %v, %v", size, p.Activation.MaxPoints, err)
		}
	}
	open := importRow("gpt-image-2.5", replaceEvidence(image, `1024x1024 / 1536x1024`, `1024x1024 / 1536x1024 / 2K 等`))
	source.Specification = open
	next := CurrentConfiguration{Revision: 8, Specification: []byte(`{"schema_version":1,"operator_request_protocol":"openai_images","capabilities":[{"id":"image_generation","adapter":"openai_image","parameters":[{"name":"size","type":"enum","options":["1024x1024","1920x1080"]}]}]}`)}
	p, err := prepareXiaoxiaoExecution(c, next, source, pricing.Rule{Unit: pricing.Request, PerRequest: "2.5"})
	if err != nil || p.Activation.MaxPoints != "2.500000" {
		t.Fatalf("an open size list must retain the per-request tariff: %v", err)
	}
	q, err := parseQuoteContract(p.Activation.Constraints, id, pricing.Request, p.Activation.MaxPoints)
	if err != nil || q.FixedMaximum != 1 || !slices.Contains(q.AllowedParameters["size"].Values, "1920x1080") {
		t.Fatalf("custom size not in single-image quote contract: %v", err)
	}
	if XiaoxiaoApprovedImageSizes(raw, []string{"1920x1080"}) || XiaoxiaoApprovedImageSizes(open, []string{"4000x4000"}) {
		t.Fatal("an exhaustive list or the platform pixel cap was bypassed")
	}
}

func replaceEvidence(raw, from, to string) string {
	return string(bytes.Replace([]byte(raw), []byte(from), []byte(to), 1))
}

func TestXiaoxiaoExecutionCapturedDirectoryCoverage(t *testing.T) {
	data, err := os.ReadFile("../../../xiaoxiao-model-catalog.json")
	if os.IsNotExist(err) {
		t.Skip("optional captured catalog; synthetic evidence tests cover admission decisions")
	}
	if err != nil {
		t.Fatal(err)
	}
	var archive struct {
		API json.RawMessage `json:"catalog_api"`
	}
	if err := json.Unmarshal(data, &archive); err != nil {
		t.Fatal(err)
	}
	snapshot, err := ImportXiaoxiaoSnapshot(archive.API, XiaoxiaoCatalogScope, time.Now())
	if err != nil {
		t.Fatal(err)
	}
	evidence, err := ParseXiaoxiaoPriceEvidence(data)
	if err != nil {
		t.Fatal(err)
	}
	counts := map[string][]string{}
	statement := map[string][]string{}
	priced := map[string][]string{}
	for model, raw := range snapshot.Models {
		for _, capability := range []string{"text", "image_generation", "video_generation"} {
			if protocol := XiaoxiaoExecutionProtocol(model, capability, raw); protocol != "" {
				counts[protocol] = append(counts[protocol], model)
			}
			if protocol := XiaoxiaoStatementExecutionProtocol(model, capability, raw); protocol != "" {
				statement[protocol] = append(statement[protocol], model)
				item := evidence[model]
				item.StatementProtocol = protocol
				spec := []byte(fmt.Sprintf(`{"operator_request_protocol":%q}`, protocol))
				if model == "h3-video-flex" || model == "h3-video-prism" {
					spec = []byte(`{"operator_request_protocol":"openai_videos","capabilities":[{"parameters":[{"name":"resolution","type":"enum","options":["480p"]}]}]}`)
				}
				if xiaoxiaoStatementBase(capability, spec, item) != nil {
					priced[protocol] = append(priced[protocol], model)
				}
			}
		}
	}
	for _, protocol := range []string{"openai_chat", "openai_images", "openai_videos"} {
		ids := counts[protocol]
		slices.Sort(ids)
		t.Logf("%s: %d shape-compatible rows: %v", protocol, len(ids), ids)
		ids = statement[protocol]
		slices.Sort(ids)
		t.Logf("%s: %d statement-wire-compatible rows: %v", protocol, len(ids), ids)
		ids = priced[protocol]
		slices.Sort(ids)
		t.Logf("%s: %d display-price and statement-wire-compatible rows: %v", protocol, len(ids), ids)
	}
	wantVideo := []string{"Gemini Omni 1.2 Flash", "Muse Video 2.0", "h3-video", "h3-video-flex", "h3-video-prism", "kling-4.5-1080p", "magi-2", "sd2.0满血稳定版", "seedance2.0-cn", "seedance2.0-fast-cn"}
	if len(counts["openai_chat"]) < 2 || len(counts["openai_images"]) < 2 || slices.ContainsFunc(wantVideo, func(id string) bool { return !slices.Contains(counts["openai_videos"], id) }) ||
		!slices.Contains(counts["openai_videos"], "sd2.0-fast满血") || slices.Contains(counts["openai_videos"], "h3-video-frames") ||
		slices.Contains(counts["openai_chat"], "gpt-6.2-sol") || !slices.Contains(counts["openai_images"], "castor-midjourney-v7") {
		t.Fatal("captured coverage lost ordinary routes or enabled a nonstandard route")
	}
	if len(statement["openai_chat"]) != 43 || len(priced["openai_chat"]) != 43 || !slices.Contains(statement["openai_chat"], "gpt-6.2-sol") ||
		len(statement["openai_images"]) != 20 || !slices.Contains(statement["openai_images"], "castor-midjourney-v7") ||
		slices.ContainsFunc(wantVideo, func(id string) bool { return !slices.Contains(statement["openai_videos"], id) }) ||
		!slices.Equal(priced["openai_videos"], statement["openai_videos"]) {
		t.Fatalf("unexpected captured statement compatibility: %v", statement)
	}
	for model, want := range map[string]pricing.Rule{
		"Gemini Omni 1.2 Flash": {Unit: pricing.Request, PerRequest: "0.4"},
		"Muse Video 2.0":        {Unit: pricing.Second, PerSecond: "0.15"},
		"kling-4.5-1080p":       {Unit: pricing.Request, PerRequest: "6.8"},
		"magi-2":                {Unit: pricing.Request, PerRequest: "4"},
		"seedance2.0-cn":        {Unit: pricing.Request, PerRequest: "0.9682"},
		"seedance2.0-fast-cn":   {Unit: pricing.Request, PerRequest: "0.741"},
	} {
		item := evidence[model]
		fixed := xiaoxiaoFixedVideoBase([]byte(`{"operator_request_protocol":"openai_videos"}`), item)
		if fixed == nil || *fixed != want {
			t.Errorf("captured %s tariff: %+v, evidence: %+v", model, fixed, item)
		}
		var projected map[string]json.RawMessage
		if json.Unmarshal(projectXiaoxiaoParameterEvidence(snapshot.Models[model]), &projected) != nil || len(projected["xiaoxiao_video_contract"]) == 0 {
			t.Errorf("captured %s missing projected video contract", model)
		}
	}
	for _, model := range []string{"gpt-image-2", "gpt-image-2.6"} {
		if got := XiaoxiaoImageQualityOptions(model, snapshot.Models[model]); !slices.Equal(got, []string{"standard", "medium", "high", "auto"}) {
			t.Errorf("captured %s quality choices: %v", model, got)
		}
	}
}
