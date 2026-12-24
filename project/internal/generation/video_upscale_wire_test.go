package generation

import (
	"bytes"
	"context"
	"encoding/binary"
	"encoding/json"
	"errors"
	"io"
	"net/url"
	"path/filepath"
	"strings"
	"testing"

	"ai-drama-studio-server/internal/tempassets"
	"ai-drama-studio-server/internal/upstreammedia"
)

func TestVideoUpscaleRawValidationBeforeAdmission(t *testing.T) {
	const model = `"model":"火山-超分-720p"`
	const owner = "11111111-1111-4111-8111-111111111111"
	const key = "22222222-2222-4222-8222-222222222222"
	video := upstreammedia.VideoUpload{Field: "videos", Filename: "claimed.png", ContentType: "image/png", Data: testProbeMP4()}
	for _, tt := range []struct {
		fields string
		files  []upstreammedia.VideoUpload
		want   error
	}{
		{``, []upstreammedia.VideoUpload{video}, ErrServiceUnavailable}, // Reaches submission without a DB.
		{`,"resolution":"720p","fps":240`, []upstreammedia.VideoUpload{video}, ErrServiceUnavailable},
		{`,"resolution":"1080p"`, []upstreammedia.VideoUpload{video}, ErrStoreInput},
		{`,"fps":24`, []upstreammedia.VideoUpload{video}, ErrStoreInput},
		{`,"fps":null`, []upstreammedia.VideoUpload{video}, ErrStoreInput},
		{`,"fps":"30"`, []upstreammedia.VideoUpload{video}, ErrStoreInput},
		{`,"prompt":""`, []upstreammedia.VideoUpload{video}, ErrStoreInput},
		{`,"seconds":5`, []upstreammedia.VideoUpload{video}, ErrStoreInput},
		{`,"duration":5`, []upstreammedia.VideoUpload{video}, ErrStoreInput},
		{`,"videos":["https://example.com/source.mp4"]`, nil, ErrStoreInput},
		{`,"videos":["https://example.com/source.mp4"]`, []upstreammedia.VideoUpload{video}, ErrStoreInput},
		{``, nil, ErrStoreInput},
		{``, []upstreammedia.VideoUpload{video, video}, ErrStoreInput},
		{``, []upstreammedia.VideoUpload{{Field: "images", Data: video.Data}}, ErrStoreInput},
		{``, []upstreammedia.VideoUpload{{Field: "videos", Filename: "fake.mp4", ContentType: "video/mp4", Data: []byte("text")}}, ErrStoreInput},
	} {
		var svc Service
		_, err := svc.SubmitRawMedia(context.Background(), RawMediaRequest{
			UserID: owner, KeyID: key, Protocol: RawVideo, Body: json.RawMessage("{" + model + tt.fields + "}"), VideoFiles: tt.files,
		})
		if !errors.Is(err, tt.want) {
			t.Errorf("fields=%q files=%d: got %v; want %v", tt.fields, len(tt.files), err, tt.want)
		}
	}
}

func TestVideoUpscaleUploadDecimalBoundary(t *testing.T) {
	data := make([]byte, VideoUpscaleMaxFileBytes+1)
	source := testProbeMP4()
	copy(data, source)
	mdat := len(source) - 12
	binary.BigEndian.PutUint32(data[mdat:], uint32(VideoUpscaleMaxFileBytes-mdat))
	files := []upstreammedia.VideoUpload{{Field: "videos", Data: data[:VideoUpscaleMaxFileBytes]}}
	if err := validateVideoUpscaleUpload(files); err != nil {
		t.Fatal(err)
	}
	if err := validateVideoUploads(files); !errors.Is(err, ErrStoreInput) {
		t.Fatalf("ordinary reference accepted upscale size: %v", err)
	}
	files[0].Data = data
	binary.BigEndian.PutUint32(data[mdat:], uint32(len(data)-mdat))
	if err := validateVideoUpscaleUpload(files); !errors.Is(err, ErrStoreInput) {
		t.Fatalf("one byte above the decimal limit accepted: %v", err)
	}
}

func TestVideoUpscaleBindsFreshSettingsAndStagesSignedSource(t *testing.T) {
	const (
		owner = "11111111-1111-4111-8111-111111111111"
		job   = "22222222-2222-4222-8222-222222222222"
	)
	ctx := context.Background()
	source := testProbeMP4()
	copy(source[8:12], "qt  ")
	files := []upstreammedia.VideoUpload{{Field: "videos", Data: source}}
	if err := validateVideoUpscaleUpload(files); err != nil || files[0].Filename != "source.mov" || files[0].ContentType != "video/quicktime" {
		t.Fatalf("validated source metadata: %q %q; %v", files[0].Filename, files[0].ContentType, err)
	}
	body := map[string]json.RawMessage{}
	if err := validateVideoUpscaleSettings(body, "1080p"); err != nil {
		t.Fatal(err)
	}
	req := SubmitRequest{ModelID: "火山-超分-1080p", Capability: "video_generation", rawMedia: RawVideo, videoFiles: files}
	frozen := json.RawMessage(`{"resolution":"1080p","fps":30}`)
	contract := dispatchContract{MediaInputTransport: "url", VideoUpscale: "1080p"}
	if err := bindRawMediaContract(ctx, req, body, frozen, dispatchContract{MediaInputTransport: "url"}); !errors.Is(err, ErrAdmission) {
		t.Fatalf("missing frozen upscale contract accepted: %v", err)
	}
	if err := bindRawMediaContract(ctx, req, body, json.RawMessage(`{"resolution":"1080p","fps":60}`), contract); !errors.Is(err, ErrAdmission) {
		t.Fatalf("different frozen fps bound: %v", err)
	}
	if err := bindRawMediaContract(ctx, req, body, frozen, contract); err != nil {
		t.Fatal(err)
	}
	contract.PlatformUpscaleFPS = []int{60, 120}
	if err := bindRawMediaContract(ctx, req, body, frozen, contract); !errors.Is(err, ErrAdmission) {
		t.Fatalf("30 fps default should not bypass a published subset: %v", err)
	}
	body["fps"] = json.RawMessage(`60`)
	if err := bindRawMediaContract(ctx, req, body, json.RawMessage(`{"resolution":"1080p","fps":60}`), contract); err != nil {
		t.Fatalf("allowed fps failed: %v", err)
	}
	body["fps"] = json.RawMessage(`30`)
	if _, err := stageHostedInputs(ctx, nil, owner, job, req.Capability, body, files, nil, ""); !errors.Is(err, ErrTemporaryHosting) {
		t.Fatalf("required hosting fail-closed: %v", err)
	}
	store, err := tempassets.New(tempassets.Config{Dir: filepath.Join(t.TempDir(), "inputs"), PublicOrigin: "https://assets.example.com", Secret: bytes.Repeat([]byte("k"), 32)})
	if err != nil {
		t.Fatal(err)
	}
	ids, err := stageHostedInputs(ctx, store, owner, job, req.Capability, body, files, nil, "")
	if err != nil || len(ids) != 1 {
		t.Fatalf("staging failed: ids=%v err=%v", ids, err)
	}
	var urls []string
	if err := json.Unmarshal(body["videos"], &urls); err != nil || len(urls) != 1 || len(body) != 3 || string(body["resolution"]) != `"1080p"` || string(body["fps"]) != "30" {
		t.Fatal("expected one video URL with the bound settings")
	}
	u, err := url.Parse(urls[0])
	if err != nil || u.Scheme != "https" || u.Host != "assets.example.com" || strings.TrimPrefix(u.Path, tempassets.PublicPath) != ids[0] {
		t.Fatal("video URL was not issued by the service")
	}
	f, meta, err := store.Open(ids[0], u.Query().Get("expires"), u.Query().Get("signature"))
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	got, err := io.ReadAll(f)
	if err != nil || !bytes.Equal(got, source) || meta.MIME != "video/quicktime" {
		t.Fatalf("hosted source changed: MIME=%q err=%v", meta.MIME, err)
	}
}
