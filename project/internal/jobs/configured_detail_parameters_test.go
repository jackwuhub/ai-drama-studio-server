package jobs

import (
	"reflect"
	"testing"
)

func TestConfiguredDetailUsesCurrentFieldsWithoutChangingAmounts(t *testing.T) {
	spec := []byte(`{"capabilities":[{"id":"video_generation","parameters":[
		{"name":"prompt","label":"提示词","type":"text"},
		{"name":"resolution","label":"当前分辨率","type":"enum","options":["1080p"]},
		{"name":"duration_seconds","label":"时长","type":"integer"},
		{"name":"audio","label":"音轨","type":"boolean"},
		{"name":"removed","label":"旧字段","type":"integer"}],"field_order":["audio","resolution","duration_seconds"]}]}`)
	params := []byte(`{"prompt":"private","resolution":"1080p","count":5,"audio":false,"unknown":12,"removed":"private"}`)
	e := detailEvidence{mediaDetailEvidence: mediaDetailEvidence{
		currentSpecification: spec, storedParameters: params, requestedSeconds: "5", requestedResolution: "1080p",
		width: "1920", height: "1080", actualSeconds: "5",
	}}
	want := []DetailParameter{{"audio", "音轨", "否"}, {"resolution", "当前分辨率", "1080p"}, {"duration_seconds", "时长", "5"}}
	d := configuredGenerationDetails("video_generation", e)
	if d == nil || !reflect.DeepEqual(d.Parameters, want) || d.VideoResolution == nil || d.ActualSeconds == nil {
		t.Fatalf("unexpected configured detail: %+v", d)
	}
	// Changing the current configuration changes the view of the same task.
	e.currentSpecification = []byte(`{"capabilities":[{"id":"video_generation","parameters":[{"name":"audio","label":"生成声音","type":"boolean"}]}]}`)
	d = configuredGenerationDetails("video_generation", e)
	if d == nil || !reflect.DeepEqual(d.Parameters, []DetailParameter{{"audio", "生成声音", "否"}}) || d.VideoResolution != nil || d.ActualSeconds != nil {
		t.Fatalf("stale fields displayed: %+v", d)
	}
	e.currentSpecification = []byte("{}")
	if d = configuredGenerationDetails("video_generation", e); d != nil {
		t.Fatalf("missing configuration exposed parameters: %+v", d)
	}
}

func TestConfiguredDetailDoesNotExposePrivateValues(t *testing.T) {
	spec := []byte(`{"capabilities":[{"id":"image_generation","parameters":[
		{"name":"prompt","label":"提示词","type":"enum","options":["private"]},
		{"name":"size","label":"尺寸","type":"enum","options":["https://private.invalid","1024x1024"]},
		{"name":"steps","label":"步数","type":"integer"},
		{"name":"extra","label":"附加","type":"text"}]}]}`)
	params := []byte(`{"prompt":"private","size":"https://private.invalid","steps":"123","extra":"private"}`)
	if rows := projectConfiguredParameters("image_generation", spec, params, mediaDetailEvidence{}); len(rows) != 0 {
		t.Fatalf("unsafe values exposed: %+v", rows)
	}
}

func TestConfiguredDetailKeepsHistoricalValueForCurrentField(t *testing.T) {
	spec := []byte(`{"capabilities":[{"id":"video_generation","parameters":[{"name":"resolution","label":"分辨率","type":"enum","options":["1080p"]}]}]}`)
	rows := projectConfiguredParameters("video_generation", spec, []byte(`{"resolution":"720p"}`), mediaDetailEvidence{})
	if !reflect.DeepEqual(rows, []DetailParameter{{"resolution", "分辨率", "720p"}}) {
		t.Fatalf("historical value lost: %+v", rows)
	}
}
