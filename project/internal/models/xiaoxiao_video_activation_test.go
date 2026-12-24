package models

import (
	"encoding/json"
	"fmt"
	"strings"
	"testing"
	"time"

	"ai-drama-studio-server/internal/pricing"
)

const omniCatalogVideo = `{"id":"Gemini Omni 1.2 Flash","category":"video","endpoint":"POST /v1/videos · GET /v1/videos/{id}","currency":"CNY","pricing_cny":"¥0.4/次","billing_mode":"tiered_expr","description":"Gemini Omni 1.2 Flash 原生音视频生成线路（POST /v1/videos · 一口价 ¥0.4/次，自带同步音轨）。\n• 清晰度与时长：360P / 720P 支持 3–15 整数秒，1080P 支持 3–11 整数秒（默认 720P、5 秒）；画幅支持 16:9 / 9:16。\n• 支持模式：文生视频（0 图）、首帧图生（1 图）、首尾帧过渡（2 图，全清晰度上限 10 秒）与多图参考（最多 9 张 JPG/PNG/WebP，单张 ≤18MB）；不支持参考视频与参考音频。\n• 提示词与保障：提示词 1–25,000 字；一口价 ¥0.4/次，生成失败自动全额退额。\n• 防误审参数：支持透传 face_guard（auto / off / eye_split / face_sketch）与显式 mode；多图含人脸参考建议传 face_guard=\"eye_split\" 降低审核误杀。"}`

func TestXiaoxiaoFixedVideoContractAndQuote(t *testing.T) {
	const id = "Gemini Omni 1.2 Flash"
	const version = "95000000-0000-4000-8000-000000000001"
	payload := []byte(`{"currency":"CNY","count":1,"data":[` + omniCatalogVideo + `]}`)
	snapshot, err := ImportXiaoxiaoSnapshot(payload, XiaoxiaoCatalogScope, time.Now())
	if err != nil {
		t.Fatal(err)
	}
	rows, err := ParseXiaoxiaoPriceEvidence(payload)
	if err != nil {
		t.Fatal(err)
	}
	const template = `{"schema_version":1,"operator_request_protocol":"openai_videos","capabilities":[{"id":"video_generation","adapter":"aicost_video","parameters":[{"name":"prompt","type":"text"}]}]}`
	row := snapshot.Models[id]
	contract, ok := XiaoxiaoVideoExecutionContract(id, row)
	if !ok || contract.BillingUnit != pricing.Request || contract.DefaultSeconds != 5 || contract.DefaultResolution != "720p" || contract.DefaultAspectRatio != "" || contract.PromptMaxRunes != 25000 {
		t.Fatalf("invalid exact contract: %+v", contract)
	}
	if !contract.OptionsValid(3, "360p", "9:16") || contract.OptionsValid(15, "1080p", "9:16") || contract.OptionsValid(5, "480p", "") {
		t.Fatalf("incorrect per-resolution limits: %+v", contract)
	}
	item := rows[id]
	base := xiaoxiaoFixedVideoBase([]byte(template), item)
	if base == nil || base.Unit != pricing.Request || base.PerRequest != "0.4" || XiaoxiaoStatementExecutionProtocol(id, "video_generation", row) != "openai_videos" {
		t.Fatalf("expected exact video route and confirmed 0.4/request benchmark: %+v", item)
	}
	sale, ok := xiaoxiaoFollowRule(*base, "10")
	if !ok || sale.PerRequest != "0.44" {
		t.Fatalf("incorrect markup: %+v", sale)
	}
	candidate := activationCandidate{OfferingID: version, PriceID: version, UpstreamModel: id, Capability: "video_generation", Scope: XiaoxiaoCatalogScope}
	source := PriceSource{ModelID: id, Provider: "xiaoxiao", BillingMode: BillingResponseUsage, Specification: row}
	activation, err := prepareXiaoxiaoExecution(candidate, CurrentConfiguration{Specification: []byte(template)}, source, sale)
	if err != nil {
		t.Fatal(err)
	}
	activation.Activation.ID = version
	quote, err := activationQuoteContract(activation.Activation)
	if err != nil || quote.StatementOnly || quote.RequestSeconds || len(quote.ParameterPairs) != 1 {
		t.Fatalf("unexpected quote contract: %+v, %v", quote, err)
	}
	source.BillingMode, source.XiaoxiaoStatementMarkup = BillingXiaoxiaoStatement, "10"
	statement, err := prepareXiaoxiaoExecution(candidate, CurrentConfiguration{Specification: []byte(template)}, source, sale)
	if err != nil {
		t.Fatal(err)
	}
	statement.Activation.ID = version
	statementQuote, err := activationQuoteContract(statement.Activation)
	if err != nil || !statementQuote.StatementOnly || statementQuote.RequestSeconds || len(statementQuote.ParameterPairs) != 1 ||
		statement.Activation.MaxPoints != activation.Activation.MaxPoints || !equalCatalogJSON(statement.params, activation.params) {
		t.Fatalf("statement changed fixed request settings or hold: %+v, %v", statementQuote, err)
	}
	for _, check := range []struct {
		resolution string
		seconds    int
		valid      bool
	}{{"360p", 3, true}, {"720p", 15, true}, {"1080p", 11, true}, {"1080p", 12, false}, {"480p", 5, false}} {
		raw := []byte(fmt.Sprintf(`{"resolution":%q,"count":%d}`, check.resolution, check.seconds))
		bound, err := pricing.DeriveBounds(quote, activation.Activation.Price, raw)
		if (err == nil) != check.valid || check.valid && bound.Maximum != (pricing.Usage{Requests: 1}) {
			t.Errorf("wrong bounds for %s: %+v, %v", raw, bound, err)
		}
	}
	m := PublicModel{OfferingID: version, Capability: "video_generation", Price: PublicPrice{Unit: "request", MaxPoints: activation.Activation.MaxPoints}}
	_ = json.Unmarshal(activation.params, &m.Parameters)
	m.API = apiCapabilities("video_generation", activation.Activation.Constraints)
	projectPublicCapabilities(&m, activation.Activation.Constraints, false)
	if len(m.Modes) != 1 || m.Modes[0] != "text_to_video" || len(m.ParameterPairs) != 1 || m.Parameters["aspect_ratio"] == nil {
		t.Fatalf("wrong public contract: %+v", m)
	}
}

func TestXiaoxiaoFixedVideoInvalidCatalogEvidence(t *testing.T) {
	for _, check := range []struct {
		old, new string
		runnable bool
	}{
		{"POST /v1/videos · GET /v1/videos/{id}", "/v1/videos", false},
		{"360P / 720P 支持 3–15 整数秒", "360P / 720P 秒数依模型", false},
		{"文生视频", "仅图生视频", false},
		{"提示词 1–25,000 字", "支持提示词", false},
		{"¥0.4/次", "¥0.7/次", true}, // Structured quote conflicts with the two descriptive quotes.
		{"¥0.4/次", "¥0.4/次起", true},
	} {
		row := strings.Replace(omniCatalogVideo, check.old, check.new, 1)
		payload := []byte(`{"currency":"CNY","count":1,"data":[` + row + `]}`)
		evidence, err := ParseXiaoxiaoPriceEvidence(payload)
		if err != nil {
			t.Fatal(err)
		}
		item := evidence["Gemini Omni 1.2 Flash"]
		base := xiaoxiaoFixedVideoBase([]byte(`{"operator_request_protocol":"openai_videos"}`), item)
		if (item.VideoContract != nil) != check.runnable || check.new == "¥0.7/次" && (base == nil || base.PerRequest != "0.7") || check.new != "¥0.7/次" && check.new == "¥0.7/次" && (base == nil || base.PerRequest != "0.7") || check.new != "¥0.7/次" && base != nil {
			t.Errorf("unsupported substitution passed: %+v, result: %+v", check, item)
		}
	}
}

func TestXiaoxiaoOutputSecondVideoRates(t *testing.T) {
	const id = "Other Native Video"
	const row = `{"id":"Other Native Video","category":"video","endpoint":"POST /v1/videos · GET /v1/videos/{id}","currency":"CNY","pricing_cny":"720p: ¥0.15/秒 | 1080p: ¥0.2/秒","billing_mode":"tiered_expr","description":"Other Native Video 原生视频生成（POST /v1/videos · 按输出秒数 按分辨率计费，失败自动退额）。\n• 规格参数：清晰度 720p / 1080p；时长 3–15 整数秒；画幅 16:9 / 9:16。\n• 支持模式：文生视频（0 图）。\n• 提示词最长 10000 字；720p ¥0.15/秒 · 1080p ¥0.2/秒。"}`
	const template = `{"schema_version":1,"operator_request_protocol":"openai_videos","capabilities":[{"id":"video_generation","adapter":"aicost_video","parameters":[%s]}]}`
	for _, check := range []struct{ name, raw, selections, want string }{
		{"no universal rate", row, "", ""},
		{"single confirmed resolution", row, `{"name":"resolution","type":"enum","options":["720p"]}`, "0.15"},
		{"equal vetted rates", strings.ReplaceAll(row, "¥0.2/秒", "¥0.15/秒"), "", "0.15"},
		{"contradiction", strings.Replace(row, "¥0.2/秒", "¥0.22/秒", 1), `{"name":"resolution","type":"enum","options":["1080p"]}`, "0.22"},
		{"summary floor", strings.ReplaceAll(row, "¥0.2/秒", "¥0.2/秒起"), `{"name":"resolution","type":"enum","options":["720p"]}`, ""},
		{"reference duration", strings.Replace(row, "失败自动退额", "参考视频时长计入", 1), `{"name":"resolution","type":"enum","options":["720p"]}`, ""},
	} {
		t.Run(check.name, func(t *testing.T) {
			evidence, err := ParseXiaoxiaoPriceEvidence([]byte(`{"currency":"CNY","count":1,"data":[` + check.raw + `]}`))
			if err != nil {
				t.Fatal(err)
			}
			base := xiaoxiaoFixedVideoBase([]byte(fmt.Sprintf(template, check.selections)), evidence[id])
			if check.want == "" && base != nil || check.want != "" && (base == nil || base.Unit != pricing.Second || base.PerSecond != check.want) {
				t.Fatalf("want per-second rule %q, got %+v, row %+v", check.want, base, evidence[id])
			}
		})
	}
}
