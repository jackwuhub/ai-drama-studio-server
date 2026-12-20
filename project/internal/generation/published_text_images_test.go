package generation

import (
	"bytes"
	"encoding/base64"
	"encoding/json"
	"image"
	"image/png"
	"testing"

	"ai-drama-studio-server/internal/models"
)

func TestPublishedTextImagesUseProtocolScopedInlinePolicy(t *testing.T) {
	var blob bytes.Buffer
	if err := png.Encode(&blob, image.NewRGBA(image.Rect(0, 0, 2, 2))); err != nil {
		t.Fatal(err)
	}
	encoded := base64.StdEncoding.EncodeToString(blob.Bytes())
	makeBody := func(uri string, count int, protocol TextProtocol) map[string]json.RawMessage {
		field := "messages"
		var parts []any
		for range count {
			if protocol == TextResponses {
				parts = append(parts, map[string]any{"type": "input_image", "image_url": uri})
				field = "input"
			} else {
				parts = append(parts, map[string]any{"type": "image_url", "image_url": map[string]string{"url": uri}})
			}
		}
		value, _ := json.Marshal([]any{map[string]any{"role": "user", "content": parts}})
		return map[string]json.RawMessage{field: value}
	}
	input := models.TextImageInput{Name: "images", MaxCount: 1, MaxBytes: 4096, MIMETypes: []string{"image/png"}}
	config := map[string]models.TextImageInput{wireOpenAIChat: input}
	uri := "data:image/png;base64," + encoded
	for _, c := range []struct {
		p     TextProtocol
		uri   string
		count int
		allow bool
	}{
		{TextOpenAI, uri, 1, true}, {TextOpenAI, uri, 2, false}, {TextOpenAI, "https://example.invalid/image.png", 1, false},
		{TextOpenAI, "data:image/jpeg;base64," + encoded, 1, false}, {TextResponses, uri, 1, false},
	} {
		if err := validatePublishedTextImages(c.p, makeBody(c.uri, c.count, c.p), config); (err == nil) != c.allow {
			t.Fatalf("protocol %s, count %d: %v", c.p, c.count, err)
		}
	}
	input.Required = true
	config[wireOpenAIResponses] = input
	if err := validatePublishedTextImages(TextResponses, makeBody(uri, 1, TextResponses), config); err != nil {
		t.Fatal(err)
	}
	if err := validatePublishedTextImages(TextResponses, map[string]json.RawMessage{"input": json.RawMessage(`"only text"`)}, config); err == nil {
		t.Fatal("ignored required input")
	}
}
