package wallet

import "testing"

func TestSavedMediaParameters(t *testing.T) {
	tests := []struct {
		kind, snapshot, validated string
		want                      MediaParameters
	}{
		{"video_generation", `{"requested_seconds":5,"requested_resolution":"720p","requested_aspect_ratio":"16:9"}`, "", MediaParameters{Seconds: 5, Resolution: "720p", AspectRatio: "16:9"}},
		{"image_edit", `{"requested_image_size":"1024x1536","requested_aspect_ratio":"2:3"}`, "", MediaParameters{Size: "1024x1536", AspectRatio: "2:3"}},
		{"image_generation", `{"requested_image_size":"2K","requested_aspect_ratio":"16:9"}`, "", MediaParameters{Resolution: "2k", AspectRatio: "16:9"}},
		{"image_generation", `{"requested_image_size":"1024x1536","requested_aspect_ratio":"2:3"}`, `{"size":"1024x1536","resolution":"2k"}`, MediaParameters{Size: "1024x1536", Resolution: "2k", AspectRatio: "2:3"}},
		{"video_generation", `{"requested_resolution":"720p","requested_seconds":5}`, `{"size":"1280x720","resolution":"720p"}`, MediaParameters{Size: "1280x720", Resolution: "720p", Seconds: 5}},
		{"video_generation", "", `{"count":5,"resolution":"720p","aspect_ratio":"16:9","prompt":"private"}`, MediaParameters{Seconds: 5, Resolution: "720p", AspectRatio: "16:9"}},
		{"video_generation", "", `{"count":1,"resolution":"480p"}`, MediaParameters{Resolution: "480p"}},
		{"image_generation", `{}`, `{"size":"1024x1024"}`, MediaParameters{}},
		{"image_generation", `{"requested_image_size":"https://private.example","requested_aspect_ratio":"private"}`, "", MediaParameters{}},
		{"text", `{"requested_seconds":5}`, "", MediaParameters{}},
	}
	for _, tc := range tests {
		row := Consumption{Type: tc.kind}
		row.setMediaParameters([]byte(tc.snapshot), []byte(tc.validated))
		got := MediaParameters{}
		if row.MediaParameters != nil {
			got = *row.MediaParameters
		}
		if got != tc.want {
			t.Errorf("%s: got %+v, want %+v", tc.kind, got, tc.want)
		}
	}
}
