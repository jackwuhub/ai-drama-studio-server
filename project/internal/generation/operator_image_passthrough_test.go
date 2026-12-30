package generation

import (
	"bytes"
	"context"
	"encoding/json"
	"testing"

	"ai-drama-studio-server/internal/modeltemplate"
	"ai-drama-studio-server/internal/upstreammedia"
)

func TestConfiguredImageEditForwardsSelectedParameters(t *testing.T) {
	c := configuredProbePreset("image_edit")
	c.Parameters = []modeltemplate.Field{
		{Name: "prompt", Type: "text", Label: "提示词"},
		{Name: "resolution", Type: "enum", Label: "分辨率", Options: []string{"1920x1080"}},
		{Name: "aspect_ratio", Type: "enum", Label: "画面比例", Options: []string{"16:9"}},
	}
	tmpl := configuredProbeTemplate("gpt-image-2", c)
	source := configuredProbePNG(t)
	posts := 0
	choice := configuredProbeChoice{capability: c, mode: ProbeImageToImage, config: operatorProbeConfig{
		target: dispatchRecord{Capability: "image_edit", Model: tmpl.ModelID},
		clients: operatorProbeClients{media: mockProbeMedia{imageEdit: func(_ context.Context, body map[string]json.RawMessage, image []byte, _ string) (upstreammedia.ImageResult, error) {
			posts++
			if string(body["resolution"]) != `"1920x1080"` || string(body["aspect_ratio"]) != `"16:9"` || !bytes.Equal(image, source) {
				t.Fatal("configured parameters or reference changed")
			}
			return upstreammedia.ImageResult{}, upstreammedia.ErrTransport
		}}},
	}}
	s := &Service{}
	plan, err := s.buildConfiguredProbe(tmpl, choice, ConfiguredProbeInput{
		Parameters: map[string]json.RawMessage{"prompt": []byte(`"改成绿色"`), "resolution": []byte(`"1920x1080"`), "aspect_ratio": []byte(`"16:9"`)},
		Files:      map[string][][]byte{"images": {source}},
	})
	if err != nil {
		t.Fatal(err)
	}
	s.RunOperatorProbe(t.Context(), plan, func(OperatorProbeUpdate) {})
	if posts != 1 {
		t.Fatalf("posts=%d", posts)
	}
}

func TestConfiguredImageParametersPreserveValues(t *testing.T) {
	for _, mode := range []string{ProbeTextToImage, ProbeImageToImage} {
		p := operatorProbePrepared{mode: mode}
		if err := p.prepareConfiguredMedia(map[string]json.RawMessage{
			"prompt": []byte(`"fixture"`), "resolution": []byte(`"2K"`),
			"aspect_ratio": []byte(`"16:9"`), "count": []byte("2"), "custom_option": []byte("true"),
		}); err != nil {
			t.Fatal(err)
		}
		if string(p.body["n"]) != "2" || string(p.body["custom_option"]) != "true" || string(p.body["resolution"]) != `"2K"` || string(p.body["aspect_ratio"]) != `"16:9"` {
			t.Fatal("configured values changed")
		}
	}
}
