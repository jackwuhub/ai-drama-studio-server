package modelicon

import "testing"

func TestForModel(t *testing.T) {
	for _, tc := range []struct{ raw, model, want string }{
		{"", "GPT-6.1-terra", "openai"},
		{"", "gpt-image-mj-v7", "midjourney"},
		{"", "seedance2.0-480p", "jimeng"},
		{"https://www.aicost.me/icon.png", "gpt-example", "https://www.aicost.me/icon.png"},
		{"https://www.aicost.me/icon.png?secret=x", "claude-foo", "claude"},
		{"https://other.invalid/icon.png", "private-unknown", ""},
		{"", "happywan-seconds", "wan"},
		{"", "H3满血版", "hailuo"},
		{"", "h3-video-flex", "hailuo"},
		{"", "minimax-h3-768p", "hailuo"},
		{"", "XR-h3-video", ""},
		{"", "happywan-unverified", ""},
	} {
		if got := ForModel(tc.raw, tc.model); got != tc.want {
			t.Errorf("ForModel(%q, %q) = %q, want %q", tc.raw, tc.model, got, tc.want)
		}
	}
}
