package models

import (
	"encoding/json"
	"os"
	"testing"
	"time"
)

func TestZZVideoDiag(t *testing.T) {
	d, _ := os.ReadFile("../../../xiaoxiao-model-catalog.json")
	var a struct {
		API json.RawMessage `json:"catalog_api"`
	}
	_ = json.Unmarshal(d, &a)
	s, e := ImportXiaoxiaoSnapshot(a.API, XiaoxiaoCatalogScope, testingNow())
	if e != nil {
		t.Fatal(e)
	}
	p, e := ParseXiaoxiaoPriceEvidence(d)
	if e != nil {
		t.Fatal(e)
	}
	for _, id := range []string{"Gemini Omni 1.2 Flash", "Muse Video 2.0", "h3-video", "h3-video-flex", "h3-video-prism", "kling-4.5-1080p", "magi-2", "seedance2.0-cn", "seedance2.0-fast-cn", "sd2.0-fast满血", "h3-video-frames"} {
		row := s.Models[id]
		item := p[id]
		c, ok := XiaoxiaoVideoExecutionContract(id, row)
		t.Log(id, "endpoint", xiaoxiaoEvidenceString(func() json.RawMessage {
			var m map[string]json.RawMessage
			_ = json.Unmarshal(row, &m)
			return m["endpoint"]
		}()), "contract", ok, c, "evidence", item.Reason, item.Basis, item.BaseRule, item.ExecutionProtocol, item.VideoContract != nil)
	}
}
func testingNow() time.Time { return time.Now() }
