package generation

import (
	"context"
	"encoding/json"
	"errors"
	"sort"
	"time"

	"ai-drama-studio-server/internal/media"
	"ai-drama-studio-server/internal/models"
	"ai-drama-studio-server/internal/pricing"
	"ai-drama-studio-server/internal/tempassets"
	"ai-drama-studio-server/internal/upstreammedia"
)

// Read the active tariff before fetching any input. Admission independently
// rechecks the frozen tariff and refuses a missing duration if it changed.
func (s *Service) referenceDurationTariff(ctx context.Context, req PostpayRequest) (bool, error) {
	tx, err := s.DB.Begin(ctx)
	if err != nil {
		return false, err
	}
	defer tx.Rollback(context.WithoutCancel(ctx))
	id := req.AcceptedModel.OfferingID
	if id == "" {
		id, err = (repository{tx: tx}).postpayOffering(ctx, req.ModelID, req.Capability)
		if err != nil {
			return false, err
		}
	}
	schema, err := models.ReadAdmissionSchema(ctx, tx)
	if err != nil {
		return false, err
	}
	a, err := models.ReadActivationForAdmission(ctx, tx, id, time.Now().UTC(), schema)
	if errors.Is(err, models.ErrReviewUnavailable) {
		return false, nil
	}
	return pricing.HasReferenceVideoSeconds(a.Price.Rule), err
}

// Each clip is rounded up to a whole second. Remote clips are copied before
// dispatch so the measured bytes and submitted bytes cannot diverge.
func measureReferenceVideos(ctx context.Context, body map[string]json.RawMessage, files []upstreammedia.VideoUpload) (uint64, map[string][]byte, error) {
	var total uint64
	snapshots := map[string][]byte{}
	add := func(data []byte) error {
		if _, err := media.ValidateVideoSource(data); err != nil {
			return ErrStoreInput
		}
		seconds, err := media.VideoDurationCeiling(data)
		if err != nil || seconds == 0 || seconds > pricing.MaxReferenceVideoSeconds-total {
			return ErrStoreInput
		}
		total += seconds
		return nil
	}
	for field, raw := range body {
		kind, list := models.VideoMaterialSlot(field)
		if kind != "video" {
			continue
		}
		var urls []string
		if list {
			if json.Unmarshal(raw, &urls) != nil {
				return 0, nil, ErrStoreInput
			}
		} else {
			var single string
			if json.Unmarshal(raw, &single) != nil {
				return 0, nil, ErrStoreInput
			}
			urls = []string{single}
		}
		for _, source := range urls {
			data, ok := snapshots[source]
			if !ok {
				var err error
				data, err = media.FetchInputVideo(ctx, source)
				if err != nil {
					return 0, nil, ErrStoreInput
				}
				snapshots[source] = data
			}
			if err := add(data); err != nil {
				return 0, nil, err
			}
		}
	}
	for _, file := range files {
		if kind, _ := models.VideoMaterialSlot(file.Field); kind == "video" {
			if err := add(file.Data); err != nil {
				return 0, nil, err
			}
		}
	}
	if total == 0 {
		return 0, nil, ErrStoreInput
	}
	return total, snapshots, nil
}

func stageReferenceSnapshots(ctx context.Context, store *tempassets.Store, owner, job string, body map[string]json.RawMessage, snapshots map[string][]byte) ([]string, error) {
	if store == nil {
		return nil, ErrTemporaryHosting
	}
	urls := make([]string, 0, len(snapshots))
	for url := range snapshots {
		urls = append(urls, url)
	}
	sort.Strings(urls)
	uploads := make([]tempassets.Upload, 0, len(urls))
	for _, url := range urls {
		uploads = append(uploads, tempassets.Upload{Field: "reference_video", MIME: "video/mp4", Data: snapshots[url]})
	}
	assets, err := store.PutBatch(ctx, owner, job, uploads)
	if err != nil {
		return nil, err
	}
	replace := map[string]string{}
	ids := make([]string, len(assets))
	for i, asset := range assets {
		replace[urls[i]], ids[i] = asset.URL, asset.ID
	}
	for field, raw := range body {
		kind, list := models.VideoMaterialSlot(field)
		if kind != "video" {
			continue
		}
		if list {
			var values []string
			if json.Unmarshal(raw, &values) == nil {
				for i, value := range values {
					if url := replace[value]; url != "" {
						values[i] = url
					}
				}
				body[field], _ = json.Marshal(values)
			}
		} else {
			var value string
			if json.Unmarshal(raw, &value) == nil && replace[value] != "" {
				body[field], _ = json.Marshal(replace[value])
			}
		}
	}
	return ids, nil
}
