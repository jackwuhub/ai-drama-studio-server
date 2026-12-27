package media

import "testing"

func TestValidAnonymousResultURL(t *testing.T) {
	for _, raw := range []string{
		"https://www.aicost.me/static-custom/generated-images/example.png",
		"https://cdn.example.org/video.mp4?X-Amz-Signature=asset-only&X-Amz-Credential=asset-scope%2Fdate",
	} {
		if !ValidAnonymousResultURL(raw) {
			t.Error("signed or plain asset result was rejected")
		}
	}
	for _, raw := range []string{
		"http://cdn.example.org/video.mp4", "https://169.254.169.254/result", "https://service.internal/result",
		"https://user:password@cdn.example.org/result", "https://cdn.example.org:443/result",
		"https://cdn.example.org/result#fragment", "https://cdn.example.org/result?Authorization=Bearer+x",
		"https://cdn.example.org/result?%61pi_key=upstream-key", "https://cdn.example.org/result?view=Bearer%20secret",
		"https://cdn.example.org/%0d%0aevil", "https://cdn.example.org/out?sig=%0aevil",
		"https://www.aicost.me/%76%31/videos/task/content", "https://aicost.me/static/../api/token",
	} {
		if ValidAnonymousResultURL(raw) {
			t.Errorf("unsafe direct URL syntax accepted: %q", raw)
		}
	}
}
