package apikey

import (
	"testing"

	"ai-drama-studio-server/internal/models"
)

func TestUpscaleKeyCatalogDoesNotAdvertiseGenerationOptions(t *testing.T) {
	entry := catalogEntry(models.PublicModel{ID: "火山-超分-720p", Capability: "video_generation", Modes: []string{"video_upscale"},
		Parameters: map[string]any{"resolution": "720p", "fps": map[string]any{"values": []int{30, 60, 120, 240}},
			"videos": 1, "count": 15, "provider_secret": "internal"}})
	if len(entry.Parameters) != 3 || entry.Parameters["resolution"] != "720p" || entry.Parameters["fps"] == nil || entry.Parameters["videos"] != 1 {
		t.Fatalf("unexpected Key-visible parameters: %#v", entry.Parameters)
	}
}

func TestKeyCatalogDoesNotInventVideoControls(t *testing.T) {
	entry := catalogEntry(models.PublicModel{ID: "published-video", Capability: "video_generation", Modes: []string{"text_to_video"},
		Price: models.PublicPrice{Unit: "request"}, Parameters: map[string]any{"resolution": "720p", "internal_option": "private"}})
	if len(entry.Parameters) != 1 || entry.Parameters["resolution"] != "720p" {
		t.Fatalf("unexpected synthesized parameters: %#v", entry.Parameters)
	}
}
