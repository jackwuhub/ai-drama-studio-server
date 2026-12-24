package models

import (
	xiao "ai-drama-studio-server/internal/xiaoxiao/contract"
	"encoding/json"
	"strings"
	"testing"
)

func TestXiaoxiaoH3RefreshedCatalogVideoContract(t *testing.T) {
	const historicalSpec = "• 规格参数：清晰度 480p / 720p / 768p / 960p / 1080p；时长 4–30 整数秒；画幅 16:9 / 9:16 / 21:9 / 4:3 / 1:1 / 3:4"
	const liveSpec = historicalSpec + "；支持 seed / generate_audio / mute_reference_video（720p 仅 16:9/9:16，960p/1080p 上限 15 秒）"
	for id, first := range map[string]string{
		"h3-video-flex":  "H3 灵活调度版（POST /v1/videos · 弹性队列按秒计费）。",
		"h3-video-prism": "H3 多参考增强版（POST /v1/videos · 按秒分档计费）。",
	} {
		t.Run(id, func(t *testing.T) {
			endpoint, _ := json.Marshal(xiaoxiaoAsyncVideoEndpoint)
			params, _ := json.Marshal(map[string]string{"model": id, "prompt": "必填", "resolution": "480p / 720p / 768p / 960p / 1080p", "seconds": "最长 30 秒"})
			prose := func(spec string) string {
				return first + "\n• 支持模式：文生视频、图生视频、多模态参考生视频。\n" + spec + "。\n• 素材上限：提示词 ≤8000 字；参考图 ≤9 张。"
			}
			c, ok := xiaoxiaoCatalogVideoContract(id, endpoint, params, prose(liveSpec))
			if !ok || !c.OptionsValid(30, "720p", "9:16") || c.OptionsValid(10, "720p", "1:1") ||
				!c.OptionsValid(30, "768p", "1:1") || !c.OptionsValid(15, "960p", "21:9") ||
				c.OptionsValid(16, "960p", "16:9") || c.OptionsValid(16, "1080p", "16:9") {
				t.Fatalf("refreshed duration/aspect restrictions not enforced: %+v, valid %v", c, ok)
			}
			old, ok := xiaoxiaoCatalogVideoContract(id, endpoint, params, prose(historicalSpec))
			if !ok || old.Equal(c) || !old.OptionsValid(30, "1080p", "1:1") || !old.OptionsValid(30, "720p", "1:1") {
				t.Fatalf("historical derivation was changed: %+v, valid %v", old, ok)
			}
			if _, ok := xiaoxiaoCatalogVideoContract(id, endpoint, params, prose(strings.ReplaceAll(liveSpec, "15 秒", "20 秒"))); ok {
				t.Fatal("unreviewed live constraint accepted by the historical fallback")
			}
		})
	}
}

func TestXiaoxiaoReviewedFixedVideoProfiles(t *testing.T) {
	for _, tc := range []struct {
		id, endpoint, params, description, resolution string
		min, max, defaultSeconds                      uint64
		price                                         string
	}{
		{"magi-2", "/v1/videos", "{}", "MAGI-2 原生 1080P 高清视频生成（POST /v1/videos · 一口价 ¥4/次，不乘时长）。\n• 清晰度与时长：固定原生 1080P；4–28 连续整数秒（默认 5 秒）；画幅 auto / 16:9 / 9:16 / 1:1 / 4:3 / 3:4。\n• 全模态参考：支持文生与全模态参考，最多 10 张参考图 + 5 段参考视频 + 5 段参考音频（2–30s，总 ≤30s，不含 m4a），合计 ≤20 份；不支持首尾帧；提示词 ≤20000 字。\n• 计费保障：一口价 ¥4/次（不乘时长），生成失败自动全额退额。", "1080p", 4, 28, 5, "4"},
		{"kling-4.5-1080p", "/v1/videos", "{}", "Kling 4.5 可灵 1080P 超清按次版（POST /v1/videos · 一口价 ¥6.8/次）。\n• 清晰度与时长：固定 1080P 输出；支持 3–45 连续整数秒（默认 45 秒）；画幅支持 auto（默认 16:9）/ 16:9 / 9:16。\n• 支持模式：文生视频（0 图）、首帧图生视频（1 图）、双图首尾帧过渡（按顺序传 2 张图，单张 <30MB）；不支持全能参考、参考视频与参考音频。\n• 提示词与保障：提示词最长 45,000 字；一口价 ¥6.8/次，生成失败自动全额退额。", "1080p", 3, 45, 45, "6.8"},
	} {
		params := json.RawMessage(tc.params)
		contract, ok := xiaoxiaoCatalogVideoContract(tc.id, json.RawMessage(`"`+tc.endpoint+`"`), params, tc.description)
		if !ok || contract.DefaultResolution != tc.resolution || contract.DefaultSeconds != tc.defaultSeconds || contract.Resolutions[tc.resolution] != (xiao.VideoDurationBounds{Minimum: tc.min, Maximum: tc.max}) {
			t.Fatalf("invalid exact contract for %s: %+v (%v)", tc.id, contract, ok)
		}
		if !contract.OptionsValid(tc.min, tc.resolution, "") || !contract.OptionsValid(tc.max, tc.resolution, "") || contract.OptionsValid(tc.max+1, tc.resolution, "") {
			t.Fatalf("duration bounds not enforced for %s", tc.id)
		}
		rawPrice := "¥" + tc.price + "/次"
		if tc.id == "magi-2" {
			rawPrice += "（1080P · 4–28s 同价）"
		}
		row := map[string]any{"id": tc.id, "category": "video", "endpoint": tc.endpoint, "currency": "CNY", "billing_mode": "tiered_expr", "pricing_cny": rawPrice, "description": tc.description, "parameters": params}
		encodedRow, _ := json.Marshal(row)
		payload := []byte(`{"currency":"CNY","count":1,"data":[` + string(encodedRow) + `]}`)
		evidence, parseErr := ParseXiaoxiaoPriceEvidence(payload)
		item := evidence[tc.id]
		if parseErr != nil || item.BaseRule == nil || item.BaseRule.PerRequest != tc.price || item.VideoContract == nil {
			t.Fatalf("no exact request tariff for %s: %+v (%v)", tc.id, item, parseErr)
		}
	}
}

func TestXiaoxiaoSeedanceCNTextOnlySubset(t *testing.T) {
	for _, id := range []string{"seedance2.0-cn", "seedance2.0-fast-cn"} {
		description := id + " 满血按次版（POST /v1/videos · 按次计费 · ¥0.741/条）。\n• 核心能力：支持文生视频、图生视频与多图参考，支持原生人脸。\n• 规格参数：清晰度 720p；时长 5–15 秒（默认 5 秒）；全画幅（16:9 / 9:16 / 4:3 / 3:4 / 1:1 / 21:9 / adaptive）。\n• 素材上限：参考图片最多 9 张（仅公网图片 URL，不支持参考音频与参考视频）。\n• 计费说明：一口价 ¥0.741/条，失败自动全额退额。"
		params, _ := json.Marshal(map[string]string{"model": id, "prompt": "必填", "resolution": "480p / 720p / 1080p", "seconds": "按模型支持", "image": "首帧图 URL（可选）"})
		contract, ok := xiaoxiaoCatalogVideoContract(id, json.RawMessage(`"POST /v1/videos · GET /v1/videos/{id}"`), params, description)
		if !ok || contract.DefaultResolution != "720p" || contract.DefaultSeconds != 5 || contract.Resolutions["720p"].Maximum != 15 || len(contract.Resolutions) != 1 {
			t.Fatalf("invalid confirmed 720p text contract for %s: %+v", id, contract)
		}
	}
}

func TestXiaoxiaoSDStableResolutionRates(t *testing.T) {
	const id = "sd2.0满血稳定版"
	const description = "SD2.0 满血稳定版 · 全模态视频生成（POST /v1/videos · 按秒计费，参考视频不另收费）。\n" +
		"• 核心能力：支持文生视频、首尾帧图生视频与多模态全参参考，稳定高成功率。\n" +
		"• 规格参数：清晰度 480p / 720p；时长 5–15 秒（整数秒）；画幅 16:9 / 4:3 / 1:1 / 3:4 / 9:16。\n" +
		"• 素材上限：参考图 ≤9 张；参考视频 ≤3 段；参考音频 ≤3 段（合计 ≤12 项，参考视频不另收费）。\n" +
		"• 计费说明：480p ¥0.05269/秒 · 720p ¥0.1045/秒，失败自动全额退额。"
	const params = `{"model":"sd2.0满血稳定版","prompt":"必填","resolution":"480p / 720p / 1080p","seconds":"按模型支持","image":"首帧图 URL（可选）"}`
	row := map[string]json.RawMessage{"parameters": json.RawMessage(params)}
	for k, v := range map[string]string{"category": "video", "endpoint": xiaoxiaoAsyncVideoEndpoint, "billing_mode": "tiered_expr", "description": description, "pricing_cny": "720p: ¥0.1045/秒 | 480p: ¥0.0527/秒"} {
		row[k], _ = json.Marshal(v)
	}
	item := xiaoxiaoEvidenceRow(id, row)
	if !xiaoxiaoHasExecutablePrice(item) || item.VideoContract == nil || item.Basis != XiaoxiaoBasisVideoOutputSeconds ||
		len(item.ResolutionRates) != 2 || item.ResolutionRates[0] != (XiaoxiaoResolutionRate{"480p", "0.05269"}) ||
		item.ResolutionRates[1] != (XiaoxiaoResolutionRate{"720p", "0.1045"}) {
		t.Fatalf("unexpected SD rates: %+v", item)
	}
	spec := []byte(`{"operator_request_protocol":"openai_videos","capabilities":[{"parameters":[{"name":"resolution","type":"enum","options":["480p","720p"]}]}]}`)
	rates, highest, ok := xiaoxiaoStatementVideoRates(spec, item)
	if !ok || rates["480p"] != "0.05269" || rates["720p"] != "0.1045" || highest != "0.1045" {
		t.Fatalf("unexpected selectable rates: %v %s %v", rates, highest, ok)
	}
}
