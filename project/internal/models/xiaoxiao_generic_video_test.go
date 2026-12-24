package models

import (
	"encoding/json"
	"fmt"
	"strings"
	"testing"
	"time"

	"ai-drama-studio-server/internal/pricing"
	xiao "ai-drama-studio-server/internal/xiaoxiao/contract"
)

func TestXiaoxiaoFastVideoCatalog(t *testing.T) {
	const row = `{"id":"sd2.0-fast满血","category":"video","endpoint":"POST /v1/videos · GET /v1/videos/{id}","currency":"CNY","pricing_cny":"¥0.494/次","billing_mode":"tiered_expr","description":"SD2.0-Fast 满血版（POST /v1/videos · 按次一口价 ¥0.494/次）。\n• 规格参数：720P 清晰度；时长 4–15 整数秒（默认 4 秒）；全画幅（16:9 / 9:16 / 4:3 / 3:4 / 1:1 / 21:9）。\n• 素材上限：9 图 · 3 视 · 3 音（视 + 音 ≤ 3，合计 ≤ 12），后台过人脸，自带原生音频。\n• 计费保障：不乘秒数按次一口价 ¥0.494/次，生成失败自动全额退额。","parameters":{"model":"sd2.0-fast满血","prompt":"必填","resolution":"720p（固定）","seconds":"4–15 整数秒（默认 4s）","aspect_ratio":"全画幅（16:9 / 9:16 / 4:3 / 3:4 / 1:1 / 21:9）"}}`
	payload := []byte(`{"currency":"CNY","count":1,"data":[` + row + `]}`)
	snapshot, err := ImportXiaoxiaoSnapshot(payload, XiaoxiaoCatalogScope, time.Now())
	if err != nil {
		t.Fatal(err)
	}
	c, ok := XiaoxiaoVideoExecutionContract("sd2.0-fast满血", snapshot.Models["sd2.0-fast满血"])
	if !ok || c.BillingUnit != pricing.Request || c.Resolutions["720p"].Minimum != 4 || c.Resolutions["720p"].Maximum != 15 {
		t.Fatalf("unexpected contract: %+v", c)
	}
	evidence, err := ParseXiaoxiaoPriceEvidence(payload)
	if err != nil || evidence["sd2.0-fast满血"].BaseRule == nil || evidence["sd2.0-fast满血"].BaseRule.PerRequest != "0.494" {
		t.Fatalf("unexpected price evidence: %v", err)
	}
}

func TestXiaoxiaoVideoSelectionsNormalizeResolutionCase(t *testing.T) {
	c := xiao.VideoContract{Model: "video", BillingUnit: pricing.Request, PromptOnly: true,
		Resolutions:  map[string]xiao.VideoDurationBounds{"720p": {Minimum: 4, Maximum: 15}},
		AspectRatios: []string{"16:9", "9:16"}, DefaultResolution: "720p", DefaultSeconds: 4, PromptMaxRunes: 8000}
	fields := []xiaoxiaoParameter{
		{Name: "prompt", Type: "text", Required: true},
		{Name: "resolution", Type: "enum", Options: []string{"720p", "720P"}, Default: json.RawMessage(`"720P"`)},
	}
	params, _, ok := xiaoxiaoVideoSelections(c, fields)
	if !ok || len(params["resolution"].Values) != 1 || params["resolution"].Default != "720p" {
		t.Fatalf("unexpected normalized selection: %+v", params)
	}
	fields[1].Options = append(fields[1].Options, "1080p")
	if _, _, ok := xiaoxiaoVideoSelections(c, fields); ok {
		t.Fatal("accepted an unsupported resolution")
	}
}

func TestXiaoxiaoGenericPromptVideoContract(t *testing.T) {
	const description = "新模型（POST /v1/videos · 按次一口价 ¥0.494/次）。\n" +
		"• 规格参数：720P 清晰度；时长 4–15 整数秒（默认 4 秒）；全画幅（16:9 / 9:16 / 1:1）。"
	const params = `{"model":"new-video","prompt":"必填","resolution":"720p（固定）","seconds":"4–15 整数秒"}`
	for _, tc := range []struct {
		name, description, endpoint, params string
		valid                               bool
	}{
		{"new model", description, "/v1/videos", params, true},
		{"wrong endpoint", description, "/v1/other", params, false},
		{"frames only", description + "\n不支持文生视频", "/v1/videos", params, false},
		{"missing bounds", strings.Replace(description, "4–15 整数秒", "依模型决定", 1), "/v1/videos", `{"model":"new-video","prompt":"必填"}`, false},
		{"mixed units", description + "另收 ¥0.1/秒。", "/v1/videos", params, false},
		{"required image", description, "/v1/videos", `{"model":"new-video","prompt":"必填","image":"必填"}`, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			endpoint, _ := json.Marshal(tc.endpoint)
			c, ok := xiaoxiaoGenericPromptVideoContract("new-video", endpoint, []byte(tc.params), tc.description)
			if ok != tc.valid {
				t.Fatalf("contract = %+v, valid = %v", c, ok)
			}
			if !ok {
				return
			}
			if !c.PromptOnly || c.BillingUnit != pricing.Request || c.Resolutions["720p"].Maximum != 15 || c.DefaultSeconds != 4 {
				t.Fatalf("unexpected contract: %+v", c)
			}
			body := map[string]json.RawMessage{"model": json.RawMessage(`"new-video"`), "prompt": json.RawMessage(`"hello"`),
				"seconds": json.RawMessage(`4`), "resolution": json.RawMessage(`"720p"`)}
			if _, _, ok := c.Normalize(body); !ok {
				t.Fatal("valid text request rejected")
			}
			body["reference_images"] = json.RawMessage(`["https://example.com/image.png"]`)
			if _, _, ok := c.Normalize(body); ok {
				t.Fatal("unconfirmed reference field accepted")
			}
		})
	}
}

func TestXiaoxiaoGenericVideoResolutionRestrictionsAndFrames(t *testing.T) {
	const description = "视频（POST /v1/videos · 按秒分档计费）。\n" +
		"• 支持模式：首帧 / 首尾帧图生视频（不支持纯文生）。\n" +
		"• 规格参数：清晰度 480p / 720p / 1080p；时长 4–30 整数秒；画幅 16:9 / 9:16 / 1:1（720p 仅支持 16:9/9:16，1080p 上限 15 秒）。\n" +
		"• 素材上限：提示词 ≤8000 字；首尾帧 ≤2 张（first_frame / last_frame）。\n" +
		"• 计费说明：480p ¥0.1/秒起，最高 1080p ¥0.3/秒。"
	row := map[string]any{"id": "frame-video", "category": "video", "endpoint": "/v1/videos",
		"currency": "CNY", "billing_mode": "tiered_expr", "pricing_cny": "480p: ¥0.1/秒 | 720p: ¥0.2/秒 | 1080p: ¥0.3/秒", "description": description}
	payload, _ := json.Marshal(map[string]any{"currency": "CNY", "count": 1, "data": []any{row}})
	snapshot, err := ImportXiaoxiaoSnapshot(payload, XiaoxiaoCatalogScope, time.Now())
	if err != nil {
		t.Fatal(err)
	}
	evidence, err := ParseXiaoxiaoPriceEvidence(payload)
	if err != nil {
		t.Fatal(err)
	}
	c, ok := XiaoxiaoVideoExecutionContract("frame-video", snapshot.Models["frame-video"])
	if !ok || !c.FramesOnly || c.PromptOnly || c.Resolutions["1080p"].Maximum != 15 ||
		c.OptionsValid(16, "1080p", "16:9") || c.OptionsValid(5, "720p", "1:1") {
		t.Fatalf("invalid restricted contract: %+v", c)
	}
	body := map[string]json.RawMessage{"model": json.RawMessage(`"frame-video"`), "prompt": json.RawMessage(`"hello"`),
		"seconds": json.RawMessage(`5`), "resolution": json.RawMessage(`"720p"`), "aspect_ratio": json.RawMessage(`"16:9"`)}
	if _, _, ok := c.Normalize(body); ok {
		t.Fatal("missing first frame accepted")
	}
	body["start_frame"] = json.RawMessage(`"https://example.com/frame"`)
	if _, _, ok := c.Normalize(body); !ok {
		t.Fatal("first frame rejected")
	}
	body["reference_images"] = json.RawMessage(`["https://example.com/other"]`)
	if _, _, ok := c.Normalize(body); ok {
		t.Fatal("unconfirmed reference accepted")
	}
	spec := []byte(`{"schema_version":1,"operator_request_protocol":"openai_videos","capabilities":[{"id":"video_generation","adapter":"aicost_video","parameters":[{"name":"resolution","type":"enum","options":["720p"]}],"inputs":[{"name":"start_frame","required":true,"max_count":1,"max_bytes":1048576,"mime_types":["image/png"]}]}]}`)
	base := xiaoxiaoFixedVideoBase(spec, evidence["frame-video"])
	if base == nil || base.PerSecond != "0.2" {
		t.Fatalf("incorrect rate: %+v", base)
	}
	id := "95000000-0000-4000-8000-000000000001"
	source := PriceSource{ModelID: "frame-video", Provider: "xiaoxiao", BillingMode: BillingResponseUsage, Specification: snapshot.Models["frame-video"]}
	candidate := activationCandidate{OfferingID: id, PriceID: id, UpstreamModel: "frame-video", Capability: "video_generation", Scope: XiaoxiaoCatalogScope}
	if _, err := prepareXiaoxiaoExecution(candidate, CurrentConfiguration{Specification: spec}, source, *base); err != nil {
		t.Fatal(fmt.Errorf("frame activation: %w", err))
	}
}

func TestXiaoxiaoMixedVideoUnitsCannotActivate(t *testing.T) {
	item := XiaoxiaoPriceEvidence{Protocol: "openai_videos",
		Components: []XiaoxiaoPriceComponent{{Quantity: "output_seconds", Unit: "second"}, {Quantity: "request", Unit: "request"}}}
	if !xiaoxiaoVideoPriceHasMixedUnits(item.Components) ||
		xiaoxiaoStatementBase("video_generation", []byte(`{"operator_request_protocol":"openai_videos"}`), item) != nil {
		t.Fatal("mixed billing must remain inactive")
	}
}

func TestXiaoxiaoScalarVideoPriceScope(t *testing.T) {
	for _, tc := range []struct {
		price, description string
		unit               pricing.Unit
		valid              bool
	}{
		{"¥0.022/秒", "按秒计费 ¥0.022/秒，按实际成片秒数结算", pricing.Second, true},
		{"¥3.8/次（480P 全能参考 · 3–45s 同价）", "一口价 ¥3.8/次（3–45 秒同价）", pricing.Request, true},
		{"¥3.8/次（480P 全能参考 · 3–40s 同价）", "一口价 ¥3.8/次", pricing.Request, false},
		{"¥0.022/秒", "按秒 ¥0.022/秒，参考视频另外计费", pricing.Second, false},
		{"¥0.022/秒", "按秒 ¥0.023/秒", pricing.Second, false},
	} {
		c := xiao.VideoContract{BillingUnit: tc.unit, Resolutions: map[string]xiao.VideoDurationBounds{"480p": {Minimum: 3, Maximum: 45}}}
		_, ok := xiaoxiaoScopedScalarVideoPrice(&c, tc.price, tc.description)
		if ok != tc.valid {
			t.Errorf("%s: got %v", tc.price, ok)
		}
	}
}
