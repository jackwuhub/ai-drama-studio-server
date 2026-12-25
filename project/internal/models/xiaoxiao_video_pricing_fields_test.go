package models

import (
	"encoding/json"
	"fmt"
	"testing"
	"time"

	"ai-drama-studio-server/internal/pricing"
	xiao "ai-drama-studio-server/internal/xiaoxiao/contract"
)

func TestXiaoxiaoVideoPriceIgnoresExecutionSwitches(t *testing.T) {
	t.Setenv("XIAOXIAO_MEDIA_HOSTS", "media.example.net")
	const model = "sd2.0-fast满血"
	const row = `{"id":"sd2.0-fast满血","category":"video","endpoint":"POST /v1/videos · GET /v1/videos/{id}","currency":"CNY","pricing_cny":"¥0.494/次","billing_mode":"tiered_expr","description":"SD2.0-Fast 满血版（POST /v1/videos · 按次一口价 ¥0.494/次）。\n• 规格参数：720P 清晰度；时长 4–15 整数秒（默认 4 秒）；全画幅（16:9 / 9:16 / 4:3 / 3:4 / 1:1 / 21:9）。\n• 素材上限：9 图 · 3 视 · 3 音（视 + 音 ≤ 3，合计 ≤ 12），后台过人脸，自带原生音频。\n• 计费保障：不乘秒数按次一口价 ¥0.494/次，生成失败自动全额退额。","parameters":{"model":"sd2.0-fast满血","prompt":"必填","resolution":"720p（固定）","seconds":"4–15 整数秒（默认 4s）","aspect_ratio":"全画幅（16:9 / 9:16 / 4:3 / 3:4 / 1:1 / 21:9）"}}`
	snapshot, err := ImportXiaoxiaoSnapshot([]byte(`{"currency":"CNY","count":1,"data":[`+row+`]}`), XiaoxiaoCatalogScope, time.Now())
	if err != nil {
		t.Fatal(err)
	}
	video, ok := XiaoxiaoVideoExecutionContract(model, snapshot.Models[model])
	if !ok {
		t.Fatal("missing video contract")
	}
	const base = `{"schema_version":1,"operator_request_protocol":"openai_videos","capabilities":[{"id":"video_generation","adapter":"aicost_video","parameters":[{"name":"prompt","type":"text","required":true},{"name":"resolution","type":"enum","options":["720p"]},{"name":"duration_seconds","type":"integer","minimum":4,"maximum":15},{"name":"aspect_ratio","type":"enum","options":["16:9","9:16"]}%s]}]}`
	var previous *pricing.Rule
	for _, audio := range []string{"", `,{"name":"audio","type":"boolean","default":true}`, `,{"name":"audio","type":"boolean","default":false}`} {
		raw := json.RawMessage(fmt.Sprintf(base, audio))
		fields := xiaoxiaoVideoPricingFields(raw)
		if len(fields) != 1 || fields[0].Name != "resolution" {
			t.Fatalf("unexpected pricing fields: %+v", fields)
		}
		params, _, ok := xiaoxiaoVideoSelections(video, fields)
		if !ok || len(params["resolution"].Values) != 1 {
			t.Fatal("pricing selection rejected")
		}
		item := XiaoxiaoPriceEvidence{VideoContract: &video, Protocol: "openai_videos", ExecutionProtocol: "openai_videos", BaseRule: &pricing.Rule{Unit: pricing.Request, PerRequest: "0.494"}, Type: string(pricing.Request)}
		rule := xiaoxiaoFixedVideoBase(raw, item)
		if rule == nil || previous != nil && *previous != *rule {
			t.Fatalf("switch changed price: %+v", rule)
		}
		previous = rule
		source := PriceSource{ModelID: model, Provider: xiaoxiaoPriceProvider, BillingMode: BillingXiaoxiaoStatement, XiaoxiaoStatementMarkup: "0", Specification: snapshot.Models[model]}
		const id = "95000000-0000-4000-8000-000000000001"
		candidate := activationCandidate{OfferingID: id, PriceID: id, UpstreamModel: model, Capability: "video_generation", Scope: XiaoxiaoCatalogScope}
		prepared, err := prepareXiaoxiaoExecution(candidate, CurrentConfiguration{Specification: raw}, source, *rule)
		if err != nil {
			t.Fatalf("execution with audio %s: %v", audio, err)
		}
		prepared.Activation.ID = id
		quote, err := activationQuoteContract(prepared.Activation)
		if err != nil {
			t.Fatal(err)
		}
		for _, value := range []string{"true", "false"} {
			if audio == "" {
				break
			}
			bounds, err := pricing.DeriveBounds(quote, prepared.Activation.Price, []byte(`{"count":8,"resolution":"720p","aspect_ratio":"16:9","audio":`+value+`}`))
			if err != nil || bounds.Expected.Requests != 1 || bounds.Maximum.Requests != 1 {
				t.Fatalf("audio %s changed request pricing: %+v %v", value, bounds, err)
			}
		}
		var frozen struct {
			Video xiao.VideoContract `json:"xiaoxiao_video_contract"`
		}
		if err := json.Unmarshal(prepared.Activation.Constraints, &frozen); err != nil {
			t.Fatal(err)
		}
		body := map[string]json.RawMessage{"model": json.RawMessage(`"sd2.0-fast满血"`), "prompt": json.RawMessage(`"scene"`), "audio": json.RawMessage("true")}
		_, _, accepted := frozen.Video.Normalize(body)
		if accepted != (audio != "") {
			t.Fatalf("audio control %q accepted = %v", audio, accepted)
		}
		body["audio"] = json.RawMessage(`"true"`)
		if _, _, ok := frozen.Video.Normalize(body); ok {
			t.Fatal("accepted non-boolean audio")
		}
	}
	// Non-price fields cannot make a catalog rate incomparable. Their
	// execution validation remains independent.
	raw := []byte(`{"operator_request_protocol":"openai_videos","capabilities":[{"parameters":[{"name":"resolution","type":"enum","options":["720p"]},{"name":"audio","type":"text"},{"name":"aspect_ratio","type":"enum","options":["invalid"]}]}]}`)
	item := XiaoxiaoPriceEvidence{VideoContract: &video, Protocol: "openai_videos", ExecutionProtocol: "openai_videos", BaseRule: previous, Type: string(pricing.Request)}
	if xiaoxiaoFixedVideoBase(raw, item) == nil {
		t.Fatal("non-price fields blocked price matching")
	}
	raw = []byte(`{"operator_request_protocol":"openai_videos","capabilities":[{"parameters":[{"name":"resolution","type":"enum","options":["1080p"]}]}]}`)
	if xiaoxiaoFixedVideoBase(raw, item) == nil {
		t.Fatal("fixed request price depended on resolution")
	}
	if _, _, ok := xiaoxiaoVideoSelections(video, xiaoxiaoVideoPricingFields(raw)); ok {
		t.Fatal("execution accepted an unsupported resolution")
	}
	video.BillingUnit = pricing.Second
	item.BaseRule = &pricing.Rule{Unit: pricing.Second, PerSecond: "0.494"}
	item.Type = string(pricing.Second)
	if xiaoxiaoFixedVideoBase(raw, item) != nil {
		t.Fatal("per-second price accepted an unsupported resolution")
	}
}
