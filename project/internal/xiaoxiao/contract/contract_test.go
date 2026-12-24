package contract

import "testing"

func TestMatchesVideoGeometry(t *testing.T) {
	for _, tc := range []struct {
		ratio         string
		width, height int
		matches       bool
	}{
		{"16:9", 854, 480, true}, {"16:9", 0, 480, true}, {"16:9", -1, 480, false},
		{"9:16", 480, 854, true}, {"9:16", 0, 854, false}, {"9:16", 720, 1280, false},
		{"21:9", 1120, 480, true}, {"21:9", 854, 480, false},
		{"4:3", 640, 480, true}, {"4:3", 480, 640, false},
		{"1:1", 480, 480, true}, {"1:1", 480, 496, false},
		{"3:4", 480, 640, true}, {"3:4", 640, 480, false},
		{"adaptive", 854, 480, false},
	} {
		if got := MatchesVideoGeometry(tc.ratio, tc.width, tc.height); got != tc.matches {
			t.Errorf("%s %dx%d matched = %v, want %v", tc.ratio, tc.width, tc.height, got, tc.matches)
		}
	}
}
