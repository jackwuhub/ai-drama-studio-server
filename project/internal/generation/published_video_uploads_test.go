package generation

import (
	"encoding/json"
	"testing"

	"ai-drama-studio-server/internal/aicost"
	"ai-drama-studio-server/internal/models"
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
