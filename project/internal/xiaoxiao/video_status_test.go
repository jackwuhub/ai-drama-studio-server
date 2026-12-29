package xiaoxiao

import "testing"

func TestVideoStatusRequiresRecognizedUpstreamValue(t *testing.T) {
	for _, tc := range []struct{ raw, want string }{
		{"queued", "queued"}, {"pending", "queued"}, {"submitted", "queued"},
		{"not_started", "queued"}, {"not_start", "queued"},
		{"running", "processing"}, {"processing", "processing"}, {"in_progress", "processing"},
		{"success", "succeeded"}, {"SUCCEEDED", "succeeded"}, {"completed", "succeeded"},
		{"failed", "failed"}, {"failure", "failed"}, {"rejected", "failed"},
		{"error", "failed"}, {"canceled", "failed"}, {"cancelled", "failed"}, {"content_filter", "failed"},
		{"", ""}, {"unknown", ""}, {"almost_done", ""},
	} {
		if got := videoStatus(tc.raw); got != tc.want {
			t.Errorf("videoStatus(%q) = %q, want %q", tc.raw, got, tc.want)
		}
	}
}
