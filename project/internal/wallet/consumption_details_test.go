package wallet

import "testing"

func TestConsumptionUsageDetails(t *testing.T) {
	text := Consumption{Type: "text"}
	text.setUsageDetails([]byte(`{"stream":false,"input_tokens":12,"output_tokens":3}`),
		[]byte(`{"uncached_input":7,"cache_read":5,"cache_write":0,"output":3}`))
	if text.Stream == nil || *text.Stream || text.InputTokens == nil || *text.InputTokens != 12 ||
		text.OutputTokens == nil || *text.OutputTokens != 3 || text.CacheRead == nil || *text.CacheRead != 5 {
		t.Fatalf("recorded text details: %+v", text)
	}
	legacy := Consumption{Type: "text"}
	legacy.setUsageDetails(nil, []byte(`{"uncached_input":7,"cache_read":5,"output":3}`))
	if legacy.Stream != nil || legacy.InputTokens == nil || *legacy.InputTokens != 12 || legacy.OutputTokens == nil || *legacy.OutputTokens != 3 {
		t.Fatalf("legacy usage: %+v", legacy)
	}
	for _, observed := range []string{`{"usage_unavailable":true}`, `{"operator_confirmed":true}`} {
		missing := Consumption{Type: "text"}
		missing.setUsageDetails([]byte(observed), []byte(`{"uncached_input":0,"output":0,"cache_read":0}`))
		if missing.InputTokens != nil || missing.OutputTokens != nil || missing.CacheRead != nil {
			t.Fatalf("unverified usage shown: %+v", missing)
		}
	}
	media := Consumption{Type: "image_generation"}
	media.setUsageDetails(nil, []byte(`{"uncached_input":0,"output":0,"requests":1}`))
	if media.InputTokens != nil || media.OutputTokens != nil {
		t.Fatalf("invented media tokens: %+v", media)
	}
}

func TestConsumptionMediaUsageUsesRecordedResults(t *testing.T) {
	image := Consumption{Type: "image_generation"}
	image.setUsageDetails([]byte(`{"_has_task":false,"result_width":1024,"result_height":1024}`), nil)
	if image.RequestMode != "同步" || image.MediaUsage == nil || image.MediaUsage.Images == nil || *image.MediaUsage.Images != 1 {
		t.Fatalf("image: %+v", image)
	}
	async := Consumption{Type: "image_edit"}
	async.setUsageDetails([]byte(`{"_has_task":true}`), nil)
	if async.RequestMode != "异步" || async.MediaUsage != nil {
		t.Fatalf("pending image: %+v", async)
	}
	video := Consumption{Type: "video_generation"}
	video.setUsageDetails([]byte(`{"actual_seconds":4,"result_resolution":"480p"}`), []byte(`{"Seconds":4}`))
	if video.RequestMode != "异步" || video.MediaUsage == nil || video.MediaUsage.BillableSeconds == nil ||
		*video.MediaUsage.BillableSeconds != 4 || video.MediaUsage.Resolution != "480p" {
		t.Fatalf("video: %+v", video)
	}
	unknown := Consumption{Type: "video_generation"}
	unknown.setUsageDetails([]byte(`{"usage_unavailable":true,"result_resolution":"private-url"}`), []byte(`{"seconds":4}`))
	if unknown.MediaUsage != nil {
		t.Fatalf("unverified usage: %+v", unknown)
	}
}
