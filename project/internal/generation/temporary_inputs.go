package generation

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"strings"

	"ai-drama-studio-server/internal/media"
	"ai-drama-studio-server/internal/models"
	"ai-drama-studio-server/internal/tempassets"
	"ai-drama-studio-server/internal/upstreammedia"
)

var ErrTemporaryHosting = errors.New("temporary input HTTPS hosting is not configured")

// stageHostedInputs converts already-validated local bytes to signed URLs.
// Existing HTTPS inputs stay unchanged. It never downloads caller URLs.
func stageHostedInputs(ctx context.Context, store *tempassets.Store, owner, job, capability string, body map[string]json.RawMessage, files []upstreammedia.VideoUpload, reference []byte, extension string) ([]string, error) {
	type slot struct {
		field string
		index int
	}
	var uploads []tempassets.Upload
	var slots []slot
	values := map[string][]string{}
	appendUpload := func(field, mime string, data []byte) {
		slots = append(slots, slot{field, len(values[field])})
		values[field] = append(values[field], "")
		uploads = append(uploads, tempassets.Upload{Field: field, MIME: mime, Data: data})
	}
	if capability == "image_edit" && len(reference) > 0 {
		appendUpload("image", "image/"+extension, reference)
	} else if capability == "video_generation" {
		for field, raw := range body {
			if !models.IsVideoMaterial(field) {
				continue
			}
			var list []string

			if json.Unmarshal(raw, &list) != nil {
				var single string
				if json.Unmarshal(raw, &single) != nil {
					return nil, ErrStoreInput
				}
				list = []string{single}

			}

			for _, value := range list {
				if !strings.HasPrefix(value, "data:") {
					values[field] = append(values[field], value)
					continue
				}
				header, data, ok := strings.Cut(value, ",")
				if !ok || !strings.HasPrefix(header, "data:image/") || !strings.HasSuffix(header, ";base64") {
					return nil, ErrStoreInput
				}
				decoded, err := base64.StdEncoding.Strict().DecodeString(data)
				if err != nil {
					return nil, ErrStoreInput
				}
				kind, err := media.ValidateImage(decoded)
				if err != nil || header != "data:"+kind+";base64" {
					return nil, ErrStoreInput
				}
				appendUpload(field, kind, decoded)
			}
		}
		for _, f := range files {
			appendUpload(f.Field, f.ContentType, f.Data)
		}
	}
	if len(uploads) == 0 {
		return nil, nil
	}
	if store == nil {
		return nil, ErrTemporaryHosting
	}
	assets, err := store.PutBatch(ctx, owner, job, uploads)
	if err != nil {
		return nil, err
	}
	ids := make([]string, len(assets))
	for i, asset := range assets {
		ids[i] = asset.ID
		target := slots[i]
		values[target.field][target.index] = asset.URL
	}
	for field, list := range values {
		_, isList := models.VideoMaterialSlot(field)
		if !isList {
			body[field], _ = json.Marshal(list[0])
		} else {
			body[field], _ = json.Marshal(list)
		}
	}
	return ids, nil
}
