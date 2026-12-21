package models

import "testing"

func TestOfferingConnectivityWireUsesProductionDefault(t *testing.T) {
	for _, tc := range []struct{ endpoint, config, want string }{
		{"chat", `{"text_wire_protocols":["gemini_generate_content","anthropic_messages","openai_chat"]}`, "openai_chat"},
		{"chat", `{"text_wire_protocols":["openai_responses","anthropic_messages"]}`, "anthropic_messages"},
		{"chat", `{"text_wire_protocols":["gemini_generate_content","openai_responses"]}`, "openai_responses"},
		{"chat", `{"text_wire_protocol":"gemini_generate_content"}`, "gemini_generate_content"},
		{"chat", `{}`, ""},
		{"image_edit", `{"image_wire_protocol":"gemini_generate_content"}`, "gemini_generate_content"},
		{"image_generation", `{}`, "openai_images"},
		{"video_generation", `{"media_input_transport":"url"}`, "openai_videos"},
	} {
		if got := connectivityWire(tc.endpoint, []byte(tc.config)); got != tc.want {
			t.Fatalf("wire(%q, %s) = %q; want %q", tc.endpoint, tc.config, got, tc.want)
		}
	}
}
