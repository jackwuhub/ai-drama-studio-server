package models

import (
	"encoding/json"
	"testing"
)

func TestXiaoxiaoVideoReferenceCountsFromCatalogProse(t *testing.T) {
	for _, tc := range []struct {
		name, description string
	}{
		{"count first", "• 素材上限：9 图 · 3 视 · 3 音（视 + 音 ≤ 3，合计 ≤ 12），后台过人脸。"},
		{"field first", "• 素材上限：提示词 ≤8000 字；参考图 ≤9 张；参考视频 ≤3 段（单段 ≤15 秒）；参考音频 ≤3 段（单段 ≤15 秒）。"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			evidence := parseXiaoxiaoParameterEvidence("video", json.RawMessage(`"POST /v1/videos · GET /v1/videos/{id}"`), tc.description, nil)
			counts := map[string]uint{}
			for _, medium := range evidence.Media {
				if medium.Role == "reference" {
					counts[medium.Kind] = medium.MaxCount
				}
			}
			if counts["image"] != 9 || counts["video"] != 3 || counts["audio"] != 3 {
				t.Fatalf("incorrect reference counts: %+v", counts)
			}
			if tc.name == "count first" && (evidence.Limits.MaxVideoAudio != 3 || evidence.Limits.MaxTotalMedia != 12) {
				t.Fatalf("incorrect shared limits: %+v", evidence.Limits)
			}
			if tc.name == "field first" {
				for _, medium := range evidence.Media {
					if (medium.Kind == "video" || medium.Kind == "audio") && (medium.MaxSeconds == nil || *medium.MaxSeconds != 15) {
						t.Fatalf("incorrect clip duration: %+v", medium)
					}
				}
			}
		})
	}
}
