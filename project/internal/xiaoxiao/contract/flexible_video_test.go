package contract

import (
	"encoding/json"
	"testing"
)

func TestFlexibleVideoForwardsMaterialAndUnlistedSettings(t *testing.T) {
	c := LegacyVideoContract()
	c.Flexible = true
	var body map[string]json.RawMessage
	if err := json.Unmarshal([]byte(`{"model":"h3-video","prompt":"scene","seconds":90,"resolution":"1440p","aspect_ratio":"4:5","reference_images":["https://example.com/a.png"],"reference_videos":["https://example.com/a.mp4"],"reference_audios":["https://example.com/a.wav"]}`), &body); err != nil {
		t.Fatal(err)
	}
	out, settings, ok := c.Normalize(body)
	if !ok || settings.Seconds != 90 || settings.Resolution != "1440p" || out["reference_videos"] == nil || out["reference_audios"] == nil {
		t.Fatalf("unexpected result %+v %v", settings, ok)
	}
	body["reference_images"] = json.RawMessage(`["http://127.0.0.1/private"]`)
	if _, _, ok := c.Normalize(body); ok {
		t.Fatal("accepted insecure material")
	}
	delete(body, "reference_images")
	body["seconds"] = json.RawMessage(`0`)
	if _, _, ok := c.Normalize(body); ok {
		t.Fatal("accepted zero duration")
	}
}
