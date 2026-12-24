package generation

import (
	"encoding/json"
	"errors"
	"reflect"
	"testing"

	"ai-drama-studio-server/internal/upstreammedia"
)

func TestVideoFilesUseFrozenCapabilitiesAndCombinationRules(t *testing.T) {
	files := []upstreammedia.VideoUpload{{Field: "images"}, {Field: "images"}}
	if err := validateVideoWithFiles(map[string]json.RawMessage{}, files, dispatchContract{RawVideoSources: map[string]int{"images": 1}}); !errors.Is(err, ErrStoreInput) {
		t.Fatalf("upload exceeds per-model count: %v", err)
	}
	if err := validateVideoWithFiles(map[string]json.RawMessage{}, files[:1], dispatchContract{}); !errors.Is(err, ErrAdmission) {
		t.Fatalf("unsupported uploads admitted: %v", err)
	}
	if err := validateVideoWithFiles(map[string]json.RawMessage{"start_frame": json.RawMessage(`"https://example.com/frame.png"`)}, files[:1], dispatchContract{RawVideoSources: map[string]int{"images": 1, "start_frame": 1}}); !errors.Is(err, ErrStoreInput) {
		t.Fatalf("frame and references mixed: %v", err)
	}
	body := map[string]json.RawMessage{"prompt": json.RawMessage(`"hello"`)}
	if err := validateVideoWithFiles(body, files[:1], dispatchContract{VideoReferenceImage: true, VideoImageField: "image"}); err != nil || files[0].Field != "image" || len(body) != 1 {
		t.Fatalf("legacy field mapping failed or inserted a placeholder: %v / %v / %v", err, files, body)
	}
}

func TestVideoFileFingerprintBindsBytesAndListOrder(t *testing.T) {
	a := upstreammedia.VideoUpload{Field: "images", ContentType: "image/png", Data: []byte("first")}
	b := upstreammedia.VideoUpload{Field: "images", ContentType: "image/png", Data: []byte("second")}
	if reflect.DeepEqual(fingerprintVideoUploads([]upstreammedia.VideoUpload{a, b}), fingerprintVideoUploads([]upstreammedia.VideoUpload{b, a})) {
		t.Fatal("file list order missing from fingerprint")
	}
	if err := validateVideoUploads([]upstreammedia.VideoUpload{{Field: "videos", Filename: "fake.mp4", ContentType: "video/mp4", Data: []byte("not an MP4")}}); !errors.Is(err, ErrStoreInput) {
		t.Fatalf("trusted unverified file metadata: %v", err)
	}
}
