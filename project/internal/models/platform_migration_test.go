package models

import "testing"

func TestSavedPlatformMigrationPricePresence(t *testing.T) {
	for _, raw := range []string{"", "  ", "null", " null "} {
		if hasPlatformPrice([]byte(raw)) {
			t.Errorf("unexpected price for %q", raw)
		}
		if _, err := savedPlatformPriceSource([]byte(raw)); err != nil {
			t.Errorf("empty reference %q: %v", raw, err)
		}
	}
	if !hasPlatformPrice([]byte(`{"unit":"request","per_request":"1"}`)) {
		t.Fatal("missing price")
	}
	if _, err := savedPlatformPriceSource([]byte(`{"provider":"example"}`)); err != nil {
		t.Fatal(err)
	}
	if _, err := savedPlatformPriceSource([]byte(`{"provider":123}`)); err == nil {
		t.Fatal("accepted invalid reference")
	}
}
