package generation

import (
	"encoding/json"
	"testing"

	"ai-drama-studio-server/internal/aicost"
	"ai-drama-studio-server/internal/models"
	"ai-drama-studio-server/internal/pricing"
)

func TestPublishedLocalVideoUploadLimits(t *testing.T) {
	contract := dispatchContract{PlatformVideoUploads: map[string]models.VideoUploadInput{"start_frame": {Name: "start_frame", Required: true, MaxCount: 1, MaxBytes: 3, MIMETypes: []string{"image/png"}}}}
	frame := aicost.VideoUpload{Field: "start_frame", ContentType: "image/png", Data: []byte{1, 2, 3}}
	for _, tc := range []struct {
		body  map[string]json.RawMessage
		files []aicost.VideoUpload
		ok    bool
	}{
		{nil, []aicost.VideoUpload{frame}, true},
		{nil, nil, false},
		{map[string]json.RawMessage{"start_frame": json.RawMessage(`"https://example.invalid/image"`)}, nil, false},
		{nil, []aicost.VideoUpload{frame, frame}, false},
		{nil, []aicost.VideoUpload{{Field: frame.Field, ContentType: "image/jpeg", Data: frame.Data}}, false},
		{nil, []aicost.VideoUpload{{Field: frame.Field, ContentType: frame.ContentType, Data: []byte{1, 2, 3, 4}}}, false},
	} {
		if err := validatePublishedVideoUploads(tc.body, tc.files, contract); (err == nil) != tc.ok {
			t.Fatalf("files=%d want %t got %v", len(tc.files), tc.ok, err)
		}
	}
	if err := validatePublishedVideoUploads(nil, nil, dispatchContract{}); err != nil {
		t.Fatal("legacy video contract changed")
	}
}

func TestConfiguredVideoAdmissionUsesDefaultsWithoutQuotingExtensions(t *testing.T) {
	params := map[string]pricing.ParameterSpec{
		"count":      {Minimum: 5, Maximum: 10, Numbers: []uint64{5, 10}, Default: "5"},
		"resolution": {Values: []string{"480p", "540p"}, Default: "480p"},
	}
	normalized, err := normalizeRawMediaQuoteParameters("video_generation", []byte(`{}`), params, true)
	if err != nil || string(normalized) != `{"count":5,"resolution":"480p"}` {
		t.Fatalf("defaults: %s %v", normalized, err)
	}
	if normalized, err := normalizeRawMediaQuoteParameters("video_generation", []byte(`{"aspect_ratio":"16:9"}`), params, true); err != nil || string(normalized) != `{"count":5,"resolution":"480p"}` {
		t.Fatalf("unconfigured aspect_ratio altered quote: %s %v", normalized, err)
	}
	for _, tc := range []struct {
		policy                   string
		files, skill, prompt, ok bool
	}{
		{"optional", true, false, false, true}, {"optional", false, false, false, false}, {"required", true, false, false, false},
		{"disabled", true, false, true, false}, {"disabled", true, true, false, false}, {"disabled", true, false, false, true},
		{"", true, false, false, false},
	} {
		body := map[string]json.RawMessage{}
		if tc.prompt {
			body["prompt"] = json.RawMessage(`"reference"`)
		}
		if err := bindVideoPrompt(body, dispatchContract{PlatformVideoPrompt: tc.policy}, tc.files, tc.skill); (err == nil) != tc.ok {
			t.Fatalf("%+v: %v", tc, err)
		}
	}
}
