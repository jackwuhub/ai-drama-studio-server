package generation

import (
	"bytes"
	"context"
	"errors"
	"image"
	"image/png"
	"path/filepath"
	"sync/atomic"
	"testing"
	"time"

	"ai-drama-studio-server/internal/models"
	"ai-drama-studio-server/internal/pricing"
	"ai-drama-studio-server/internal/tempassets"
)

func testCachedPNG(t *testing.T, width int) []byte {
	t.Helper()
	var b bytes.Buffer
	if err := png.Encode(&b, image.NewRGBA(image.Rect(0, 0, width, 2))); err != nil {
		t.Fatal(err)
	}
	return b.Bytes()
}

func TestXiaoxiaoImageProvisionalDoesNotWaitForCache(t *testing.T) {
	d := dispatchRecord{Capability: "image_generation"}
	rule := pricing.Rule{Unit: pricing.Request, PerRequest: "0.2", AdditivePrices: &pricing.AdditivePrices{Dimensions: []pricing.AdditiveDimension{
		{Field: "size", Unit: pricing.Request, Rates: map[string]string{"1024x1024": "0.3"}},
	}}}
	o := observedGeneration{Usage: pricing.Usage{Requests: 1}, ResultSize: "1024x1024", ImageCachePending: true, ImageSources: []string{"https://cdn.example/image"}}
	source := models.PriceSource{PlatformConfiguredSettlement: true}
	if amount, ok := xiaoxiaoProvisionalCost(d, rule, o, source); !ok || amount.String() != "0.500000" {
		t.Fatalf("expected response-based provisional charge before caching, got %s (%t)", amount.String(), ok)
	}
	o.ImageSources = nil
	if _, ok := xiaoxiaoProvisionalCost(d, rule, o, source); ok {
		t.Fatal("a pending flag alone must not make an incomplete response billable")
	}
}

func testImageResultStore(t *testing.T) *tempassets.Store {
	t.Helper()
	inputs, err := tempassets.New(tempassets.Config{Dir: filepath.Join(t.TempDir(), "assets"), PublicOrigin: "https://assets.example.com", Secret: bytes.Repeat([]byte("k"), 32)})
	if err != nil {
		t.Fatal(err)
	}
	results, err := inputs.NewResultStore()
	if err != nil {
		t.Fatal(err)
	}
	return results
}

func TestFetchVerifiedImageChoosesFirstValidAndCancelsSlow(t *testing.T) {
	pngData := testCachedPNG(t, 3)
	var calls atomic.Int32
	stopped := make(chan struct{})
	data, mime, err := fetchVerifiedImage(t.Context(), "source", func(ctx context.Context, _ string) ([]byte, error) {
		if calls.Add(1) == 1 {
			<-ctx.Done()
			close(stopped)
			return nil, ctx.Err()
		}
		return pngData, nil
	})
	if err != nil || mime != "image/png" || !bytes.Equal(data, pngData) || calls.Load() != 2 {
		t.Fatalf("calls=%d mime=%s err=%v", calls.Load(), mime, err)
	}
	select {
	case <-stopped:
	case <-time.After(time.Second):
		t.Fatal("slow request not canceled")
	}
}

func TestFetchVerifiedImageRejectsCorruptThenRetries(t *testing.T) {
	good := testCachedPNG(t, 2)
	var calls atomic.Int32
	data, _, err := fetchVerifiedImage(t.Context(), "source", func(context.Context, string) ([]byte, error) {
		if calls.Add(1) < 3 {
			return []byte("truncated"), nil
		}
		return good, nil
	})
	if err != nil || !bytes.Equal(data, good) || calls.Load() != 3 {
		t.Fatalf("calls=%d err=%v", calls.Load(), err)
	}
}

func TestBackgroundImageDownloadKeepsSlowTransferBudget(t *testing.T) {
	ctx := context.WithValue(t.Context(), backgroundImageCacheKey{}, true)
	good := testCachedPNG(t, 2)
	var calls atomic.Int32
	var budget atomic.Int64
	_, _, err := fetchVerifiedImage(ctx, "source", func(attempt context.Context, _ string) ([]byte, error) {
		deadline, _ := attempt.Deadline()
		budget.Store(int64(time.Until(deadline)))
		if calls.Add(1) == 1 {
			return nil, errors.New("network failure")
		}
		return good, nil
	})
	if err != nil || calls.Load() != 2 || time.Duration(budget.Load()) < 2*time.Minute {
		t.Fatalf("calls=%d budget=%s err=%v", calls.Load(), time.Duration(budget.Load()), err)
	}
}

func TestImageCacheFailuresKeepStages(t *testing.T) {
	_, _, err := fetchVerifiedImage(t.Context(), "source", func(context.Context, string) ([]byte, error) {
		return []byte("truncated"), nil
	})
	var phase imageCacheFailure
	if !errors.As(err, &phase) || phase.stage != "validate" {
		t.Fatalf("unexpected result: %v", err)
	}
}

func TestCacheImagesPreservesOrderAndReusesAfterCommitGap(t *testing.T) {
	s := Service{ResultAssets: testImageResultStore(t)}
	sources := []string{"https://cdn.example/first", "https://cdn.example/second"}
	images := map[string][]byte{sources[0]: testCachedPNG(t, 2), sources[1]: testCachedPNG(t, 4)}
	var calls atomic.Int32
	fetch := func(_ context.Context, source string) ([]byte, error) { calls.Add(1); return images[source], nil }
	links, expiry, err := s.cacheImageOutputs(t.Context(), testUser, testJob, sources, fetch)
	if err != nil || len(links) != 2 || time.Until(expiry) < 59*time.Minute || time.Until(expiry) > time.Hour {
		t.Fatalf("links=%d expiry=%v err=%v", len(links), expiry, err)
	}
	for i, link := range links {
		got, mime, err := s.ResultAssets.ReadResult(link)
		if err != nil || mime != "image/png" || !bytes.Equal(got, images[sources[i]]) {
			t.Fatalf("image %d: %s %v", i, mime, err)
		}
		if _, err := s.ResultAssets.AssetForURL(t.Context(), testJob, testUser, link); err == nil {
			t.Fatal("foreign ownership accepted")
		}
	}
	again, _, err := s.cacheImageOutputs(t.Context(), testUser, testJob, sources, fetch)
	if err != nil || len(again) != 2 || again[0] != links[0] || again[1] != links[1] || calls.Load() != 2 {
		t.Fatalf("reused=%v calls=%d err=%v", again, calls.Load(), err)
	}
}

func TestCacheImagesDoesNotPublishPartialFailure(t *testing.T) {
	s := Service{ResultAssets: testImageResultStore(t)}
	good := testCachedPNG(t, 2)
	links, _, err := s.cacheImageOutputs(t.Context(), testUser, testJob, []string{"good", "bad"}, func(_ context.Context, source string) ([]byte, error) {
		if source == "bad" {
			return nil, errors.New("unavailable")
		}
		return good, nil
	})
	if err == nil || len(links) != 0 {
		t.Fatalf("partial result published: %v %v", links, err)
	}
	if _, err := s.ResultAssets.ResultForField(t.Context(), testUser, testJob, imageCacheField(0, "good")); !errors.Is(err, tempassets.ErrNotFound) {
		t.Fatalf("partial batch stored: %v", err)
	}
}
