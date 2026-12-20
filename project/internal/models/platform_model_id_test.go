package models

import (
	"regexp"
	"testing"
)

func TestPlatformModelIDUsesVendorChannelAndExactUpstreamID(t *testing.T) {
	primary := PlatformModelID("aicost", AICostPrimaryScope, "shared-model")
	if primary != ChannelModelID(AICostPrimaryScope, "shared-model") || !regexp.MustCompile(`^mdl-[0-9a-f]{32}$`).MatchString(primary) {
		t.Fatalf("unexpected platform ID %q", primary)
	}
	seen := map[string]bool{primary: true}
	for _, input := range [][3]string{{"other", AICostPrimaryScope, "shared-model"}, {"aicost", "channel:second", "shared-model"}, {"aicost", AICostPrimaryScope, "Shared-model"}} {
		id := PlatformModelID(input[0], input[1], input[2])
		if seen[id] {
			t.Fatalf("different binding reused platform ID %q", id)
		}
		seen[id] = true
	}
}
