package generation

import (
	"context"
	"encoding/json"
	"strings"
	"time"

	"ai-drama-studio-server/internal/jobs"
)

// ResolveMediaResults performs one scoped query for the page. It never fetches
// upstream media or starts a generation. Signed hosted links are checked against
// their owner and job before they are exposed.
func (s *Service) ResolveMediaResults(ctx context.Context, owner, key string, ids []string) (map[string]*jobs.TaskMediaResult, error) {
	out := make(map[string]*jobs.TaskMediaResult)
	if len(ids) == 0 {
		return out, nil
	}
	if s == nil || s.DB == nil || len(ids) > 100 || !storeUUID.MatchString(owner) || key != "" && !storeUUID.MatchString(key) {
		return nil, ErrStoreInput
	}
	for _, id := range ids {
		if !storeUUID.MatchString(id) {
			return nil, ErrStoreInput
		}
	}
	tx, err := s.DB.Begin(ctx)
	if err != nil {
		return nil, err
	}
	defer tx.Rollback(context.WithoutCancel(ctx))
	records, err := (repository{tx: tx}).mediaResultRecords(ctx, owner, key, ids)
	if err != nil {
		return nil, err
	}
	now := time.Now()
	for _, d := range records {
		var o observedGeneration
		if json.Unmarshal(d.Observation, &o) != nil || o.OperatorConfirmed || o.ImageCachePending || o.VideoCachePending {
			continue
		}
		kind := "image"
		if d.Capability == "video_generation" {
			kind = "video"
		}
		result := &jobs.TaskMediaResult{}
		if links := xiaoxiaoImageURLs(d, o, now); len(links) > 0 {
			for _, link := range links {
				result.Outputs = append(result.Outputs, jobs.MediaOutput{Type: kind, URL: link, ExpiresAt: o.Expires})
			}
		} else if aicostDirectMedia(d) {
			for _, link := range aicostDirectURLs(d, o, now) {
				output := jobs.MediaOutput{Type: kind, URL: link, ExpiresAt: o.Expires}
				if kind == "video" {
					output.MIMEType = "video/mp4"
				}
				result.Outputs = append(result.Outputs, output)
			}
		} else if o.HostedExpires != nil && o.HostedExpires.After(now) && s.ResultAssets != nil {
			links := o.HostedImages
			if kind == "video" {
				links = []string{o.HostedURL}
			}
			if len(links) > 16 {
				continue
			}
			for _, link := range links {
				asset, mime, e := s.ResultAssets.DescribeResultURL(ctx, owner, d.JobID, link)
				if e != nil || kind == "image" && !strings.HasPrefix(mime, "image/") || kind == "video" && mime != "video/mp4" {
					result = nil
					break
				}
				expiry := asset.ExpiresAt
				result.Outputs = append(result.Outputs, jobs.MediaOutput{Type: kind, URL: asset.URL, MIMEType: mime, ExpiresAt: &expiry})
			}
		}
		if result != nil && len(result.Outputs) > 0 {
			out[d.JobID] = result
		}
	}
	return out, nil
}
