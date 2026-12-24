package generation

import (
	"encoding/json"
	"testing"

	"ai-drama-studio-server/internal/models"
	"ai-drama-studio-server/internal/pricing"
	"ai-drama-studio-server/internal/upstreammedia"
)

func TestPublishedLocalVideoUploadLimits(t *testing.T) {
	contract := dispatchContract{PlatformVideoUploads: map[string]models.VideoUploadInput{"start_frame": {Name: "start_frame", Required: true, MaxCount: 1, MaxBytes: 3, MIMETypes: []string{"image/png"}}}}
	frame := upstreammedia.VideoUpload{Field: "start_frame", ContentType: "image/png", Data: []byte{1, 2, 3}}
	for _, tc := range []struct {
		body  map[string]json.RawMessage
		files []upstreammedia.VideoUpload
		ok    bool
	}{
		{nil, []upstreammedia.VideoUpload{frame}, true},
		{nil, nil, false},
		{map[string]json.RawMessage{"start_frame": json.RawMessage(`"https://example.invalid/image"`)}, nil, false},
		{nil, []upstreammedia.VideoUpload{frame, frame}, false},
		{nil, []upstreammedia.VideoUpload{{Field: frame.Field, ContentType: "image/jpeg", Data: frame.Data}}, false},
		{nil, []upstreammedia.VideoUpload{{Field: frame.Field, ContentType: frame.ContentType, Data: []byte{1, 2, 3, 4}}}, false},
	} {
		if err := validatePublishedVideoUploads(tc.body, tc.files, contract); (err == nil) != tc.ok {
			t.Fatalf("files=%d want %t got %v", len(tc.files), tc.ok, err)
		}
	}
	if err := validatePublishedVideoUploads(nil, nil, dispatchContract{}); err != nil {
		t.Fatal("legacy video contract changed")
	}
}

func TestConfiguredVideoAcceptsNinetyReferencesAndConfiguredDuration(t *testing.T) {
	contract := dispatchContract{RawVideoSources: map[string]int{"images": 90},
		PlatformVideoUploads: map[string]models.VideoUploadInput{"images": {Name: "images", MaxCount: 90, MaxBytes: 1024, MIMETypes: []string{"image/png"}}}}
	file := upstreammedia.VideoUpload{Field: "images", ContentType: "image/png", Data: []byte{1}}
	files := make([]upstreammedia.VideoUpload, 91)
	for i := range files {
		files[i] = file
	}
	if err := validatePublishedVideoUploads(nil, files[:90], contract); err != nil {
		t.Fatal(err)
	}
	if err := validateVideoWithFiles(nil, files[:90], contract); err != nil {
		t.Fatal(err)
	}
	if validatePublishedVideoUploads(nil, files, contract) == nil || validateVideoWithFiles(nil, files, contract) == nil {
		t.Fatal("the saved model count, not the catalog count, must control requests")
	}
	params := map[string]pricing.ParameterSpec{"count": {Minimum: 2, Maximum: 30}}
	if raw, err := normalizeRawMediaQuoteParameters("video_generation", []byte(`{"count":30}`), params, true); err != nil || string(raw) != `{"count":30}` {
		t.Fatalf("configured duration was rejected: %s, %v", raw, err)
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
		policy            string
		skill, prompt, ok bool
	}{
		{"optional", false, false, true}, {"required", false, false, false},
		{"disabled", false, true, false}, {"disabled", true, false, false}, {"disabled", false, false, true},
		{"", false, false, false},
	} {
		body := map[string]json.RawMessage{}
		if tc.prompt {
			body["prompt"] = json.RawMessage(`"reference"`)
		}
		if err := bindVideoPrompt(body, dispatchContract{PlatformVideoPrompt: tc.policy}, tc.skill); (err == nil) != tc.ok {
			t.Fatalf("%+v: %v", tc, err)
		}
	}
}
