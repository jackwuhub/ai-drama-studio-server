package generation

import (
	"testing"

	"ai-drama-studio-server/internal/models"
)

func TestPublishedImageUploadChecksDecodedBytesAndMIME(t *testing.T) {
	slot := &models.VideoUploadInput{Name: "image", Required: true, MaxCount: 1, MaxBytes: 3, MIMETypes: []string{"image/png"}}
	for _, tc := range []struct {
		bytes int
		ext   string
		ok    bool
	}{{3, "png", true}, {4, "png", false}, {3, "jpeg", false}, {0, "png", false}} {
		if err := validatePublishedImageUpload(make([]byte, tc.bytes), tc.ext, slot); (err == nil) != tc.ok {
			t.Fatalf("%+v: %v", tc, err)
		}
	}
	if err := validatePublishedImageUpload([]byte{1}, "jpeg", nil); err != nil {
		t.Fatal("legacy constraint changed")
	}
}
