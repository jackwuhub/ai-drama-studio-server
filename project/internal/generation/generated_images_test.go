package generation

import (
	"bytes"
	"image"
	"image/png"
	"path/filepath"
	"testing"

	"ai-drama-studio-server/internal/tempassets"
	"ai-drama-studio-server/internal/upstreammedia"
)

func TestStoreGeneratedImagesPreservesUpstreamLinks(t *testing.T) {
	inputs, err := tempassets.New(tempassets.Config{Dir: filepath.Join(t.TempDir(), "assets"), PublicOrigin: "https://assets.example.com", Secret: bytes.Repeat([]byte("k"), 32)})
	if err != nil {
		t.Fatal(err)
	}
	results, err := inputs.NewResultStore()
	if err != nil {
		t.Fatal(err)
	}
	var data bytes.Buffer
	if err := png.Encode(&data, image.NewRGBA(image.Rect(0, 0, 2, 3))); err != nil {
		t.Fatal(err)
	}
	img := upstreammedia.NewSynchronousImageResult("request", "", data.Bytes()).WithAdditionalImages([]upstreammedia.ImageOutput{{Reference: "https://new-cdn.example/result"}})
	svc := Service{ResultAssets: results}
	stored, err := svc.storeGeneratedImages(t.Context(), "11111111-1111-4111-8111-111111111111", "22222222-2222-4222-8222-222222222222", img)
	if err != nil {
		t.Fatal(err)
	}
	got, mime, err := results.ReadResult(stored.ResultReference())
	if err != nil || mime != "image/png" || !bytes.Equal(got, data.Bytes()) || stored.AdditionalImages()[0].Reference != "https://new-cdn.example/result" {
		t.Fatal("stored image or upstream link mismatch", err)
	}
}
