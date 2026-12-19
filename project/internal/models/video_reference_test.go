package models

import "testing"

func TestVideoReferenceRequiresExplicitBoolean(t *testing.T) {
	for _, raw := range []string{`{}`, `{"video_reference_image":false}`, `{"video_reference_image":"true"}`, `{"video_reference_image":1}`, `null`, `{`} {
		if reviewedVideoReference([]byte(raw)) {
			t.Fatalf("unreviewed reference capability enabled: %s", raw)
		}
	}
	if !reviewedVideoReference([]byte(`{"video_reference_image":true}`)) {
		t.Fatal("reviewed video reference capability not enabled")
	}
}
