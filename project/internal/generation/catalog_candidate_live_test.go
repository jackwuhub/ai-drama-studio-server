package generation

import (
	"context"
	"encoding/json"
	"fmt"
	"math/big"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"ai-drama-studio-server/internal/aicost"
	"ai-drama-studio-server/internal/aicosttest"
	"ai-drama-studio-server/internal/media"
	"ai-drama-studio-server/internal/models"
	"ai-drama-studio-server/internal/pricing"
	"ai-drama-studio-server/internal/upstreammedia"
)

// Deliberately paid, one request per selected model. An exclusive receipt is
// written BEFORE the POST. An existing receipt is never a reason to retry.
func TestLiveCatalogCandidate(t *testing.T) {
	if os.Getenv("AICOST_PAID_CANDIDATES") != "1" {
		t.Skip("live candidate generation is opt-in")
	}
	dir := os.Getenv("AICOST_CANDIDATE_RECEIPTS")
	if !filepath.IsAbs(dir) {
		t.Fatal("use a private absolute receipt directory")
	}
	info, err := os.Stat(dir)
	if err != nil || !info.IsDir() || info.Mode().Perm() != 0700 {
		t.Fatal("receipt directory must exist with permissions 0700")
	}
	client, err := aicost.NewClient(os.Getenv("AICOST_TOKEN"))
	if err != nil {
		t.Fatal("missing provider configuration")
	}
	ledger, err := aicosttest.NewClient(os.Getenv("AICOST_TOKEN"))
	if err != nil {
		t.Fatal("missing provider ledger configuration")
	}
	ids, err := client.FetchModelIDs(t.Context())
	if err != nil {
		t.Fatal("provider model list unavailable")
	}
	raw, err := client.FetchCatalog(t.Context())
	if err != nil {
		t.Fatal("provider price catalog unavailable")
	}
	snapshot, err := models.ImportAICostSnapshot(raw, models.AICostPrimaryScope, time.Now())
	if err != nil {
		t.Fatal(err)
	}
	type candidate struct {
		model, path, resolution string
		seconds                 uint64
	}
	candidates := []candidate{
		{"gpt-image-2", "image_edit", "1024x1024", 0},
		{"VT-Happywan-Prime-480p-2", "video_reference", "480p", 5},
		{"seedance-2.0-lec-720p", "video_reference", "720p", 5},
		{"seedance2.0-fast-2", "video_reference", "720p", 5},
		{"gpt-image-2-4k", "image", "2880x2880", 0}, {"gpt-image-2.5-flare-4k", "image", "2880x2880", 0},
		{"gpt-image-2.5-sunburst-4k", "image", "2880x2880", 0}, {"gpt-image-2.6-flare", "image", "1024x1024", 0},
		{"gpt-image-2.6-flare-4k", "image", "2880x2880", 0}, {"gpt-image-2.6-sunburst-4k", "image", "2880x2880", 0},
		{"gemini-nano-banana-2.1", "gemini", "1K", 0},
		{"KL-magi-2-1080p-2", "video", "1080p", 4}, {"kling-4.5-480p", "video", "480p", 5}, {"kling-4.5-1080p", "video", "1080p", 5},
		{"seedance2.0-480p-100%", "video", "480p", 5}, {"seedance2.0-720p-100%", "video", "720p", 5},
		{"seedance2.0-guanzhuan-480p", "video", "480p", 5}, {"seedance2.0-guanzhuan-720p", "video", "720p", 5},
	}
	selection := strings.Split(os.Getenv("AICOST_CANDIDATE_MODELS"), ",")
	if len(selection) == 0 || len(selection) > 14 || selection[0] == "" {
		t.Fatal("give exact candidate IDs")
	}
	preflight := os.Getenv("AICOST_CANDIDATE_PREFLIGHT") == "1"
	for _, selected := range selection {
		index := slices.IndexFunc(candidates, func(c candidate) bool { return c.model == selected })
		if index < 0 || !slices.Contains(ids, selected) || snapshot.Models[selected] == nil {
			t.Fatalf("not an exact visible candidate: %s", selected)
		}
		c := candidates[index]
		var spec struct {
			Groups []string `json:"enable_groups"`
		}
		if json.Unmarshal(snapshot.Models[selected], &spec) != nil {
			t.Fatal("invalid catalog specification")
		}
		var highest *big.Rat
		for _, group := range spec.Groups {
			p, err := models.DecodeAICostUSDPricing(snapshot.Models[selected], group, 500000)
			if err != nil || p.Unit() != pricing.Request && p.Unit() != pricing.Second {
				continue
			}
			usage := pricing.Usage{Requests: 1}
			if p.Unit() == pricing.Second {
				usage = pricing.Usage{Seconds: c.seconds}
			}
			amount, err := p.CalculateUSD(usage)
			if err == nil && (highest == nil || highest.Cmp(amount) < 0) {
				highest = amount
			}
		}
		if highest == nil || highest.Cmp(big.NewRat(7, 1)) > 0 {
			if highest != nil {
				t.Logf("%s reference maximum USD=%s", selected, highest.FloatString(6))
			}
			if preflight {
				t.Logf("%s blocked: price missing or above ceiling", selected)
				continue
			}
			t.Fatalf("no price or reference estimate above ceiling for %s", selected)
		}
		if preflight {
			t.Logf("%s mode=%s resolution=%s seconds=%d reference ceiling USD=%s", selected, c.path, c.resolution, c.seconds, highest.FloatString(6))
			continue
		}
		t.Run(c.model, func(t *testing.T) {
			t.Parallel()
			receipt, err := os.OpenFile(filepath.Join(dir, c.model+".log"), os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
			if err != nil {
				t.Fatal("receipt already exists or cannot be created; no POST sent")
			}
			defer receipt.Close()
			write := func(format string, args ...any) {
				if _, err := fmt.Fprintf(receipt, format+"\n", args...); err != nil || receipt.Sync() != nil {
					t.Fatal("could not persist receipt")
				}
			}
			write("model=%s path=%s resolution=%s seconds=%d reference_maxUSD=%s", c.model, c.path, c.resolution, c.seconds, highest.FloatString(6))
			const prompt = "A single blue ceramic cup on a light wooden table, simple neutral studio backdrop, no text."
			ctx, cancel := context.WithTimeout(t.Context(), 7*time.Minute)
			defer cancel()
			var requestID, mime string
			var n int
			var generationErr error
			if c.path == "video" || c.path == "video_reference" {
				body, _ := json.Marshal(map[string]any{"model": c.model, "prompt": prompt, "duration": c.seconds, "resolution": c.resolution, "aspect_ratio": "16:9"})
				var result upstreammedia.VideoResult
				if c.path == "video_reference" {
					result, err = client.CreateVideoMultipartTracked(ctx, body, []upstreammedia.VideoUpload{{Field: "images", Filename: "reference.png", ContentType: "image/png", Data: validationReference}})
				} else {
					result, err = client.CreateVideoTracked(ctx, body)
				}
				requestID, generationErr = result.RequestID, err
				write("submit_request=%s task=%s status=%s error=%v", requestID, result.TaskID, result.Status, err)
				if err == nil {
					for ctx.Err() == nil {
						state, err := client.GetVideoStatus(ctx, result.TaskID)
						if err == nil && completedUpstream(state.Status) {
							data, err := client.GetVideoContent(ctx, result.TaskID)
							generationErr = err
							if err == nil {
								generationErr = media.ValidateVideo(data)
							}
							mime, n = "video/mp4", len(data)
							break
						}
						if err == nil && failedUpstream(state.Status) {
							generationErr = fmt.Errorf("terminal upstream failure: %s", state.Status)
							break
						}
						if !waitCandidate(ctx, 10*time.Second) {
							break
						}
					}
				}
			} else {
				var result upstreammedia.ImageResult
				if c.path == "gemini" {
					result, generationErr = client.CreateGeminiImage(ctx, c.model, prompt)
				} else if c.path == "image_edit" {
					body := rawMediaObject(t, `{"model":"gpt-image-2","prompt":"Restyle this reference image as a watercolor illustration, keep its composition.","n":1,"size":"1024x1024","quality":"auto","output_format":"png","moderation":"auto"}`)
					result, generationErr = client.EditImage(ctx, body, validationReference, "png")
				} else {
					body, _ := json.Marshal(map[string]any{"model": c.model, "prompt": prompt, "n": 1, "size": c.resolution, "quality": "auto", "output_format": "png", "moderation": "auto"})
					result, generationErr = client.CreateImage(ctx, body)
				}
				requestID = result.RequestID
				write("submit_request=%s task=%s status=%s error=%v", requestID, result.TaskID, result.Status, generationErr)
				if generationErr == nil {
					for result.TaskID != "" && len(result.ImageBytes()) == 0 && result.ResultReference() == "" && waitCandidate(ctx, 8*time.Second) {
						polled, err := client.GetImageResult(ctx, result.TaskID)
						if err != nil {
							continue
						}
						if failedUpstream(polled.Status) {
							generationErr = fmt.Errorf("terminal upstream failure: %s", polled.Status)
							break
						}
						result = polled
					}
					if data := result.ImageBytes(); len(data) > 0 {
						mime, generationErr = media.ValidateImage(data)
						n = len(data)
					} else if ref := result.ResultReference(); ref != "" {
						data, kind, err := downloadImage(ctx, c.model, ref, []string{"aicost.me"})
						mime, n, generationErr = kind, len(data), err
					}
				}
			}
			write("media=%s bytes=%d error=%v", mime, n, generationErr)
			var usage aicosttest.UsageSummary
			var ledgerErr error
			if requestID != "" {
				for i := 0; i < 4; i++ {
					usage, ledgerErr = ledger.ReconcileUsage(t.Context(), requestID, c.model)
					if ledgerErr == nil || !waitCandidate(t.Context(), 4*time.Second) {
						break
					}
				}
				if ledgerErr == nil {
					write("ledger=matched netUSD=%s quota_per_usd=%s", usage.USD.FloatString(6), usage.QuotaPerUSD.String())
				}
			}
			if generationErr != nil || n == 0 || mime == "" || requestID == "" || ledgerErr != nil || usage.QuotaPerUSD == nil || usage.QuotaPerUSD.Cmp(big.NewInt(500000)) != 0 {
				write("verified=false")
				t.Fatal("generation or ledger not verified; do not retry")
			}
			write("verified=true")
		})
	}
}

func waitCandidate(ctx context.Context, delay time.Duration) bool {
	timer := time.NewTimer(delay)
	defer timer.Stop()
	select {
	case <-ctx.Done():
		return false
	case <-timer.C:
		return true
	}
}
