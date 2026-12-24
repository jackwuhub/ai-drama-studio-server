package models

import "testing"

func TestXiaoxiaoDescriptionConditions(t *testing.T) {
	t.Run("mode-specific prompt and exclusions", func(t *testing.T) {
		e := parseXiaoxiaoParameterEvidence("video", nil, "• 支持模式：纯文生视频（提示词 ≤1,500 字）与首尾帧图生视频（first_frame / last_frame，提示词 ≤5,000 字）；不支持参考图/参考视频/参考音频。", nil)
		if len(e.Conditions) != 2 || e.Conditions[0].Mode != "text_to_video" || *e.Conditions[0].Maximum != 1500 || *e.Conditions[1].Maximum != 5000 {
			t.Fatalf("conditions: %+v", e.Conditions)
		}
		for _, c := range e.CapabilityClaims {
			if c.Name == "reference_video" && c.Supported {
				t.Fatalf("negation became positive: %+v", c)
			}
		}
	})
	t.Run("contradictory reference limits", func(t *testing.T) {
		e := parseXiaoxiaoParameterEvidence("video", nil, "• 支持模式：首帧 / 首尾帧图生视频（不支持纯文生与多模态音视频参考）。\n• 素材上限：参考视频 ≤3 段（单段 ≤15 秒）；参考音频 ≤3 段（单段 ≤15 秒）。", nil)
		for _, m := range e.Media {
			if m.Role == "reference" {
				t.Fatalf("prohibited reference promoted: %+v", m)
			}
		}
	})
	t.Run("resolution conditions", func(t *testing.T) {
		e := parseXiaoxiaoParameterEvidence("video", nil, "• 规格参数：清晰度 480p / 720p / 960p / 1080p；支持 seed / generate_audio（720p 仅支持 16:9/9:16，960p/1080p 上限 15 秒）。", nil)
		if len(e.Conditions) != 2 || len(e.Conditions[0].Options) != 2 || len(e.Conditions[1].Resolutions) != 2 {
			t.Fatalf("conditions: %+v", e.Conditions)
		}
	})
}

func TestXiaoxiaoVideoPriceComponents(t *testing.T) {
	got := xiaoxiaoVideoPriceComponents("¥0.022/秒 + ¥0.0033/次", "按秒 ¥0.022/秒 + ¥0.0033/次")
	if len(got) != 2 || got[0].Quantity != "output_seconds" || got[1].Rate != "0.0033" {
		t.Fatalf("fixed fee: %+v", got)
	}
	got = xiaoxiaoVideoPriceComponents("480p: ¥2.34/次 + 参考视频¥0.052/秒", "480p ¥2.34/条（参考视频 ¥0.052/秒），不传参考视频不加收")
	if len(got) != 2 || got[1].Quantity != "reference_video_seconds" {
		t.Fatalf("reference fee: %+v", got)
	}
	if got := xiaoxiaoVideoPriceComponents("¥0.022/秒 + ¥0.0033/次", "按秒 ¥0.022/秒 + ¥0.004/次"); len(got) != 0 {
		t.Fatalf("conflicting rates: %+v", got)
	}
}
