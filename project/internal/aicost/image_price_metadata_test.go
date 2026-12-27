package aicost

import "testing"

func TestImageResponsePriceParameters(t *testing.T) {
	got := imageResponsePriceParameters([]byte(`{"size":"1024x1024","data":[{"quality":"high","aspect_ratio":"1:1"},{"quality":"low","aspect_ratio":"1:1"}]}`))
	if got.Size != "1024x1024" || got.Quality != "" || got.AspectRatio != "1:1" {
		t.Fatalf("unexpected metadata: %+v", got)
	}
	got = imageResponsePriceParameters([]byte(`{"size":123,"quality":"high"}`))
	if got.Size != "" || got.Quality != "high" {
		t.Fatalf("unexpected partial metadata: %+v", got)
	}
}
