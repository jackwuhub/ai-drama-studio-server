package generation

import (
	"bytes"
	"encoding/base64"
	"encoding/json"
	"errors"
	"image"
	"image/jpeg"
	"image/png"
	"strings"
	"testing"

	"ai-drama-studio-server/internal/models"
)

func TestPublishedTextImagesUseProtocolScopedInlinePolicy(t *testing.T) {
	encoded := textImageTestPNG(t)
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
	var jpegBlob bytes.Buffer
	if err := jpeg.Encode(&jpegBlob, image.NewRGBA(image.Rect(0, 0, 2, 2)), nil); err != nil {
		t.Fatal(err)
	}
	jpegURI := "data:image/jpeg;base64," + base64.StdEncoding.EncodeToString(jpegBlob.Bytes())
	for _, c := range []struct {
		p     TextProtocol
		uri   string
		count int
		allow bool
	}{
		{TextOpenAI, uri, 1, true}, {TextOpenAI, uri, 2, false}, {TextOpenAI, "https://example.invalid/image.png", 1, false},
		{TextOpenAI, "data:image/jpeg;base64," + encoded, 1, false}, {TextResponses, uri, 1, true},
		{TextOpenAI, jpegURI, 1, false}, {TextResponses, jpegURI, 1, true},
		{TextResponses, uri, 2, true}, {TextOpenAI, "data:image/png;base64," + strings.Repeat("A", 5500), 1, false},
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
	input.MaxBytes = 32
	config[wireOpenAIResponses] = input
	if err := validatePublishedTextImages(TextResponses, makeBody(uri, 1, TextResponses), config); err == nil {
		t.Fatal("ignored configured byte limit")
	}
}

func textImageTestPNG(t *testing.T) string {
	t.Helper()
	var blob bytes.Buffer
	if err := png.Encode(&blob, image.NewRGBA(image.Rect(0, 0, 2, 2))); err != nil {
		t.Fatal(err)
	}
	return base64.StdEncoding.EncodeToString(blob.Bytes())
}

func TestNativeTextInlineImagesAndRestrictedAttachments(t *testing.T) {
	encoded := textImageTestPNG(t)
	uri := `"data:image/png;base64,` + encoded + `"`
	chatPart := `{"type":"image_url","image_url":{"url":` + uri + `,"detail":"low"}}`
	claudePart := `{"type":"image","source":{"type":"base64","media_type":"image/png","data":"` + encoded + `"}}`
	geminiPart := `{"inlineData":{"mimeType":"image/png","data":"` + encoded + `"}}`
	chat := func(part string) string { return `{"messages":[{"role":"user","content":[` + part + `]}]}` }
	responses := func(part string) string { return `{"input":[{"role":"user","content":[` + part + `]}]}` }
	gemini := func(part string) string { return `{"contents":[{"role":"user","parts":[` + part + `]}]}` }
	for _, tc := range []struct {
		name     string
		protocol TextProtocol
		body     string
		allow    bool
	}{
		{"chat inline", TextOpenAI, chat(chatPart), true},
		{"app chat inline", "", chat(chatPart), true},
		{"chat data url not HTTP", TextOpenAI, chat(`{"type":"image_url","image_url":{"url":"https://example.invalid/x"}}`), false},
		{"chat no malformed data", TextOpenAI, chat(`{"type":"image_url","image_url":{"url":"data:image/png;base64,AA=="}}`), false},
		{"chat no base64 newlines", TextOpenAI, chat(strings.Replace(chatPart, encoded, encoded+`\n`, 1)), false},
		{"chat maximum decoded image size", TextOpenAI, chat(strings.Replace(chatPart, encoded, strings.Repeat("A", base64.StdEncoding.EncodedLen(models.MaxTextImageBytes)+4), 1)), false},
		{"chat no attachment alias", TextOpenAI, chat(strings.Replace(chatPart, `"url":`, `"url":"https://example.invalid/x","URL":`, 1)), false},
		{"chat no duplicate url", TextOpenAI, chat(strings.Replace(chatPart, `"url":`, `"url":"https://example.invalid/x","url":`, 1)), false},
		{"chat no content alias", TextOpenAI, `{"messages":[{"content":"safe","Content":[{"type":"file","file":{"file_id":"file_private"}}]}]}`, false},
		{"chat no audio ref", TextOpenAI, `{"messages":[{"role":"assistant","audio":{"id":"audio_private"}}]}`, false},
		{"chat no reference file", TextOpenAI, chat(`{"type":"file","file":{"file_id":"file_private"}}`), false},
		{"responses inline", TextResponses, responses(`{"type":"input_image","image_url":` + uri + `,"file_id":null}`), true},
		{"responses no remote URL", TextResponses, responses(`{"type":"input_image","image_url":"https://example.invalid/x"}`), false},
		{"responses no reference file", TextResponses, responses(`{"type":"input_image","image_url":` + uri + `,"file_id":"file_private"}`), false},
		{"responses no remote file", TextResponses, responses(`{"type":"input_file","file_url":"https://example.invalid/x"}`), false},
		{"responses function output untouched", TextResponses, `{"input":[{"type":"function_call_output","call_id":"call_x","output":"https://example.invalid/x"}]}`, true},
		{"responses function output inline", TextResponses, `{"input":[{"type":"function_call_output","call_id":"call_x","output":[{"type":"input_image","image_url":` + uri + `}]}]}`, true},
		{"responses no function output URL", TextResponses, `{"input":[{"type":"function_call_output","call_id":"call_x","output":[{"type":"input_image","image_url":"https://example.invalid/x"}]}]}`, false},
		{"claude inline", TextAnthropic, chat(claudePart), true},
		{"claude tool result with inline image", TextAnthropic, chat(`{"type":"tool_result","tool_use_id":"tool_1","content":[` + claudePart + `]}`), true},
		{"claude no URL for tool result image", TextAnthropic, chat(`{"type":"tool_result","tool_use_id":"tool_1","content":[{"type":"image","source":{"type":"url","url":"https://example.invalid/x"}}]}`), false},
		{"claude no file type", TextAnthropic, chat(`{"type":"image","source":{"type":"file","file_id":"file_private"}}`), false},
		{"claude no document", TextAnthropic, chat(`{"type":"document","source":{"type":"url","url":"https://example.invalid/x"}}`), false},
		{"claude no system image", TextAnthropic, `{"messages":[{"role":"user","content":"hi"}],"system":[` + claudePart + `]}`, false},
		{"claude no cross wire part", TextAnthropic, chat(chatPart), false},
		{"gemini inline", TextGemini, gemini(geminiPart), true},
		{"gemini no url", TextGemini, gemini(`{"fileData":{"fileUri":"https://example.invalid/x","mimeType":"image/png"}}`), false},
		{"gemini no remote nested file", TextGemini, gemini(`{"functionResponse":{"name":"f","response":{},"parts":[{"file_data":{"fileUri":"https://example.invalid/x"}}]}}`), false},
		{"gemini no inline audio", TextGemini, gemini(strings.Replace(geminiPart, "image/png", "audio/wav", 1)), false},
		{"gemini no system inline", TextGemini, `{"contents":[{"parts":[{"text":"hi"}]}],"systemInstruction":{"parts":[` + geminiPart + `]}}`, false},
		{"gemini arbitrary function response values untouched", TextGemini, gemini(`{"functionResponse":{"name":"f","response":{"parts":[{"fileData":"data"}]}}}`), true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var body map[string]json.RawMessage
			if err := json.Unmarshal([]byte(tc.body), &body); err != nil {
				t.Fatal(err)
			}
			before, _ := json.Marshal(body)
			if err := validatePublishedTextImages(tc.protocol, body, nil); (err == nil) != tc.allow {
				t.Fatalf("allowed = %t, want %t (err = %v)", err == nil, tc.allow, err)
			}
			after, _ := json.Marshal(body)
			if !bytes.Equal(before, after) {
				t.Fatal("validation mutated the wire payload")
			}
		})
	}
}

func TestNativeTextImagePolicyUsesResolvedWire(t *testing.T) {
	for _, tc := range []struct {
		protocol TextProtocol
		wires    []string
		native   bool
	}{
		{TextOpenAI, []string{wireOpenAIChat}, true},
		{TextOpenAI, []string{wireAnthropic}, false},
		{TextOpenAI, []string{wireOpenAIResponses}, false},
		{TextOpenAI, []string{wireGeminiText}, false},
		{TextAnthropic, []string{wireOpenAIChat}, false},
		{TextAnthropic, []string{wireAnthropic}, true},
		{TextResponses, []string{wireOpenAIResponses}, true},
		{TextGemini, []string{wireGeminiText}, true},
	} {
		contract := dispatchContract{TextWireProtocols: tc.wires}
		wire, err := contract.textWire(tc.protocol)
		if err != nil {
			t.Fatal(err)
		}
		if got := nativeTextImageWire(tc.protocol, wire); got != tc.native {
			t.Errorf("protocol %s wire %s native = %t, want %t", tc.protocol, wire, got, tc.native)
		}
	}
}

func TestNativeTextImagePolicyKeepsTextBodyLimit(t *testing.T) {
	// This image is valid and well below the individual decoded-byte limit;
	// the aggregate JSON is still subject to the existing request limit.
	encoding := textImageTestPNG(t)
	body := []byte(`{"stream":false,"messages":[{"role":"user","content":[{"type":"image_url","image_url":{"url":"data:image/png;base64,` + encoding + `"}},{"type":"text","text":"` + strings.Repeat("x", 1<<20) + `"}]}]}`)
	if _, _, err := prepareGeneration(SubmitRequest{Capability: "text", KeyID: "test", TextProtocol: TextOpenAI, Body: body}); !errors.Is(err, ErrStoreInput) {
		t.Fatalf("expected total body size rejection, got %v", err)
	}
}
