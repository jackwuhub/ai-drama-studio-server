package generation

import (
	"bytes"
	"context"
	"encoding/base64"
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

func TestLocalInputsBecomeReadableHostedURLs(t *testing.T) {
	store, err := tempassets.New(tempassets.Config{Dir: filepath.Join(t.TempDir(), "inputs"), PublicOrigin: "https://assets.example.com", Secret: bytes.Repeat([]byte("k"), 32)})
	if err != nil {
		t.Fatal(err)
	}
	const owner = "11111111-1111-4111-8111-111111111111"
	const job = "22222222-2222-4222-8222-222222222222"
	for _, capability := range []string{"image_edit", "video_generation"} {
		t.Run(capability, func(t *testing.T) {
			body := map[string]json.RawMessage{"prompt": json.RawMessage(`"original prompt"`)}
			var files []upstreammedia.VideoUpload
			var reference []byte
			if capability == "image_edit" {
				reference = validationReference
			} else {
				raw, _ := json.Marshal([]string{"https://example.com/existing.png", "data:image/png;base64," + base64.StdEncoding.EncodeToString(validationReference)})
				body["images"] = raw
				files = []upstreammedia.VideoUpload{{Field: "videos", ContentType: "video/mp4", Data: []byte("validated video bytes")}}
			}
			ids, err := stageHostedInputs(context.Background(), store, owner, job, capability, body, files, reference, "png")
			if err != nil || len(ids) == 0 {
				t.Fatalf("ids=%v err=%v", ids, err)
			}
			var references []string
			if capability == "image_edit" {
				var v string
				_ = json.Unmarshal(body["image"], &v)
				references = []string{v}
			} else {
				_ = json.Unmarshal(body["images"], &references)
				if references[0] != "https://example.com/existing.png" {
					t.Fatal("existing reference changed")
				}
				references = references[1:]
				var videos []string
				_ = json.Unmarshal(body["videos"], &videos)
				references = append(references, videos...)
			}
			for _, ref := range references {
				u, e := url.Parse(ref)
				if e != nil || u.Scheme != "https" || u.Host != "assets.example.com" {
					t.Fatal("invalid hosted URL")
				}
				q := u.Query()
				id := strings.TrimPrefix(u.Path, tempassets.PublicPath)
				f, _, e := store.Open(id, q.Get("expires"), q.Get("signature"))
				if e != nil {
					t.Fatal(e)
				}
				data, e := io.ReadAll(f)
				f.Close()
				if e != nil || len(data) == 0 {
					t.Fatal("unreadable hosted data")
				}
			}
			if string(body["prompt"]) != `"original prompt"` {
				t.Fatal("prompt changed")
			}
			if err = store.Discard(context.Background(), ids); err != nil {
				t.Fatal(err)
			}
		})
	}
}

func TestHostingDisabledRejectsLocalButPreservesExistingURLs(t *testing.T) {
	body := map[string]json.RawMessage{"images": json.RawMessage(`["https://example.com/input.png"]`)}
	if _, err := stageHostedInputs(context.Background(), nil, "", "", "video_generation", body, nil, nil, ""); err != nil {
		t.Fatal(err)
	}
	if _, err := stageHostedInputs(context.Background(), nil, "", "", "image_edit", body, nil, validationReference, "png"); !errors.Is(err, ErrTemporaryHosting) {
		t.Fatal(err)
	}
	body["images"] = json.RawMessage(`["data:image/png;base64,invalid"]`)
	if _, err := stageHostedInputs(context.Background(), nil, "", "", "video_generation", body, nil, nil, ""); !errors.Is(err, ErrStoreInput) {
		t.Fatal(err)
	}
}
