package generation

import (
	"encoding/json"
	"testing"

	"ai-drama-studio-server/internal/jobs"
	"ai-drama-studio-server/internal/upstreammedia"
	"github.com/jackc/pgx/v5/pgconn"
)

func TestMediaRequestSettingsProjectOnlySafeValues(t *testing.T) {
	for _, tc := range []struct {
		name, capability, body        string
		contract                      dispatchContract
		hasDecodedReference, rawVideo bool
		files                         []upstreammedia.VideoUpload
		want                          string
	}{
		{"image edit", "image_edit", `{"size":"01024x1024","aspect_ratio":"1:1","quality":"high","output_format":"webp","n":1,"moderation":"auto","response_format":"b64_json","style":"private","prompt":"secret","image":"https://private.invalid"}`,
			dispatchContract{}, true, false, nil, `{"requested_image_size":"1024x1024","requested_aspect_ratio":"1:1","requested_image_count":1,"requested_quality":"high","requested_image_format":"webp","reference_image_count":1}`},
		{"raw video", "video_generation", `{"seconds":7,"aspect_ratio":"9:16","resolution":"720p","images":["data:image/png;base64,secret","https://private.invalid"],"audios":["https://private.invalid"],"seed":123}`,
			dispatchContract{}, false, true, []upstreammedia.VideoUpload{{Field: "videos", Filename: "private.mov", Data: []byte("secret")}},
			`{"requested_seconds":7,"requested_resolution":"720p","requested_aspect_ratio":"9:16","reference_image_count":2,"reference_video_count":1,"reference_audio_count":1}`},
		{"platform video", "video_generation", `{"duration":5,"images":["data:image/png;base64,secret"],"reference_videos":["invalid"]}`,
			dispatchContract{}, true, false, nil, `{"requested_seconds":5,"reference_image_count":1}`},
		{"upscale", "video_generation", `{"resolution":"1080p","fps":60}`,
			dispatchContract{VideoUpscale: "1080p"}, false, true, []upstreammedia.VideoUpload{{Field: "videos"}}, `{"requested_resolution":"1080p","requested_fps":60,"reference_video_count":1}`},
		{"Gemini adapter", "image_generation", `{"n":1,"quality":"high","prompt":"secret"}`,
			dispatchContract{ImageWireProtocol: "gemini_generate_content"}, false, false, nil, `{"requested_image_size":"1k","requested_aspect_ratio":"1:1"}`},
		{"unknown settings", "video_generation", `{"resolution":"https://private.invalid","aspect_ratio":{"id":"secret"},"duration":"7","fps":30,"count":1,"fake_count":10}`,
			dispatchContract{}, false, true, nil, `{}`},
		{"text", "text", `{"size":"1024x1024","aspect_ratio":"1:1","n":1}`,
			dispatchContract{}, false, false, nil, `{}`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var body map[string]json.RawMessage
			if err := json.Unmarshal([]byte(tc.body), &body); err != nil {
				t.Fatal(err)
			}
			got, err := json.Marshal(mediaRequestSettings(tc.capability, body, tc.contract, tc.hasDecodedReference, tc.rawVideo, tc.files))
			if err != nil || string(got) != tc.want {
				t.Fatalf("settings = %s, %v; want %s", got, err, tc.want)
			}
		})
	}
}

func TestMediaRequestSettingsRepositorySkipsMissingMigration(t *testing.T) {
	for _, available := range []bool{false, true} {
		steps := []storeStep{rowStep("attname='media_request_settings'", available)}
		if available {
			steps = append(steps, storeStep{sql: "AND media_request_settings IS NULL", exec: func(args []any) (pgconn.CommandTag, error) {
				got, err := json.Marshal(args[1])
				if args[0] != testJob || err != nil || string(got) != `{"requested_resolution":"720p","reference_image_count":2}` {
					t.Fatalf("stored settings: %v, %s, %v", args[0], got, err)
				}
				return pgconn.NewCommandTag("UPDATE 1"), nil
			}})
		}
		tx := &storeTx{t: t, steps: steps}
		r := repository{tx: tx}
		settings := jobs.MediaRequestSettings{RequestedResolution: "720p", RequestedQuality: "private", ReferenceImageCount: 2}
		if err := r.recordMediaRequestSettings(t.Context(), testJob, "video_generation", settings); err != nil || len(tx.steps) != 0 {
			t.Fatalf("migration available=%t, remaining=%d, err=%v", available, len(tx.steps), err)
		}
	}
}
