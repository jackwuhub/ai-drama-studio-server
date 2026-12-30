package generation

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/url"
	"sync"
	"time"

	"ai-drama-studio-server/internal/media"
	"ai-drama-studio-server/internal/models"
	"ai-drama-studio-server/internal/tempassets"
	"ai-drama-studio-server/internal/upstreammedia"
)

const maxCachedImageBatch = 64 << 20
const imageFetchConcurrency = 5

// Bound concurrent upstream image requests across all jobs on this process.
var imageFetchSlots = make(chan struct{}, 8)

// cacheImageOutputs validates every image before publishing any new links.
// Existing platform links can be reused (including decoded base64 outputs).
func (s *Service) cacheImageOutputs(ctx context.Context, owner, job string, sources []string, fetch func(context.Context, string) ([]byte, error)) (_ []string, _ time.Time, resultErr error) {
	if s.ResultAssets == nil || len(sources) == 0 || len(sources) > 16 {
		return nil, time.Time{}, tempassets.ErrUnavailable
	}
	claim := make(chan struct{})
	if existing, loaded := s.refreshes.LoadOrStore("image-host:"+job, claim); loaded {
		select {
		case <-ctx.Done():
			return nil, time.Time{}, ctx.Err()
		case <-existing.(chan struct{}):
		}
		return nil, time.Time{}, ErrReconciliation // Reload the persisted observation before retrying.
	}
	defer func() { s.refreshes.Delete("image-host:" + job); close(claim) }()
	s.cacheProgress(ctx, job, nil)
	defer func() {
		if resultErr != nil {
			work, cancel := context.WithTimeout(context.WithoutCancel(ctx), time.Second)
			defer cancel()
			s.cacheProgress(work, job, nil)
		}
	}()
	links := make([]string, len(sources))
	data := make([][]byte, len(sources))
	mimes := make([]string, len(sources))
	work, cancel := context.WithCancel(ctx)
	defer cancel()
	reporter := cacheProgressReporter{parts: make([]cacheTransfer, len(sources)), publish: func(p *float64) { s.cacheProgress(work, job, p) }}
	var wg sync.WaitGroup
	var mu sync.Mutex
	var firstErr error
	slots := make(chan struct{}, 4)
	fail := func(err error) {
		mu.Lock()
		if firstErr == nil {
			firstErr = err
			cancel()
		}
		mu.Unlock()
	}
	for i, source := range sources {
		i, source := i, source
		wg.Add(1)
		go func() {
			defer wg.Done()
			select {
			case slots <- struct{}{}:
				defer func() { <-slots }()
			case <-work.Done():
				return
			}
			// A prior attempt may have stored the batch before the DB update.
			if cached, e := s.ResultAssets.ResultForField(work, owner, job, imageCacheField(i, source)); e == nil {
				links[i] = cached.URL
				return
			}
			if b, m, e := s.ResultAssets.ReadResult(source); e == nil {
				if _, e = media.ValidateImage(b); e != nil {
					fail(e)
					return
				}
				links[i] = source
				reporter.update(i, int64(len(b)), int64(len(b)))
				_ = m
				return
			}
			if fetch == nil {
				fail(ErrEvidence)
				return
			}
			var err error
			transfer := media.WithDownloadProgress(work, func(downloaded, total int64) { reporter.update(i, downloaded, total) })
			transfer = media.WithImageProbeObserver(transfer, func(stage string, route int, n int64, elapsed time.Duration) {
				if stage == "selected" || stage == "slow_switch" || stage == "interrupted" || stage == "resumed" || stage == "range_ignored" {
					slog.Info("image download transfer", "job_id", job, "stage", stage, "route", route+1, "bytes", n, "elapsed_ms", elapsed.Milliseconds())
				}
			})
			data[i], mimes[i], err = fetchVerifiedImage(transfer, source, fetch)
			if err != nil {
				fail(err)
				return
			}
			reporter.update(i, int64(len(data[i])), int64(len(data[i])))
		}()
	}
	wg.Wait()
	if firstErr != nil {
		return nil, time.Time{}, firstErr
	}
	if err := ctx.Err(); err != nil {
		return nil, time.Time{}, err
	}
	var uploads []tempassets.Upload
	var indices []int
	total := 0
	for i, b := range data {
		if len(b) == 0 {
			continue
		}
		total += len(b)
		limit := maxCachedImageBatch
		if len(sources) == 1 {
			limit = 100 << 20
		}
		if total > limit {
			return nil, time.Time{}, ErrEvidence
		}
		uploads = append(uploads, tempassets.Upload{Field: imageCacheField(i, sources[i]), MIME: mimes[i], Data: b})
		indices = append(indices, i)
	}
	var expiry time.Time
	// Reused links are signed; use their original expiration.
	for i, link := range links {
		if link != "" {
			asset, err := s.ResultAssets.AssetForURL(ctx, owner, job, link)
			if err != nil {
				return nil, time.Time{}, err
			}
			if expiry.IsZero() || asset.ExpiresAt.Before(expiry) {
				expiry = asset.ExpiresAt
			}
			_ = i
		}
	}
	if len(uploads) > 0 {
		assets, err := s.ResultAssets.PutBatch(ctx, owner, job, uploads)
		if err != nil {
			return nil, time.Time{}, err
		}
		for n, asset := range assets {
			links[indices[n]] = asset.URL
			if expiry.IsZero() || asset.ExpiresAt.Before(expiry) {
				expiry = asset.ExpiresAt
			}
		}
	}
	if expiry.IsZero() {
		return nil, time.Time{}, errors.New("image cache has no expiration")
	}
	return links, expiry, nil
}

func imageSources(img upstreammedia.ImageResult) []string {
	outputs := append([]upstreammedia.ImageOutput{{Reference: img.ResultReference(), Bytes: img.ImageBytes()}}, img.AdditionalImages()...)
	sources := make([]string, 0, len(outputs))
	for _, o := range outputs {
		if o.Reference == "" {
			return nil
		}
		sources = append(sources, o.Reference)
	}
	return sources
}

func hasRemoteImageOutput(img upstreammedia.ImageResult) bool {
	outputs := append([]upstreammedia.ImageOutput{{Reference: img.ResultReference(), Bytes: img.ImageBytes()}}, img.AdditionalImages()...)
	for _, output := range outputs {
		if output.Reference != "" && len(output.Bytes) == 0 {
			return true
		}
	}
	return false
}

// URL outputs remain on the supplier's origin. Inline outputs have already
// been stored by storeGeneratedImages and retain their signed links.
func (s *Service) setXiaoxiaoImageURLs(ctx context.Context, owner, job string, img upstreammedia.ImageResult, o *observedGeneration) error {
	outputs := append([]upstreammedia.ImageOutput{{Reference: img.ResultReference(), Bytes: img.ImageBytes()}}, img.AdditionalImages()...)
	if len(outputs) == 0 || len(outputs) > 16 {
		return ErrEvidence
	}
	links := make([]string, 0, len(outputs))
	for _, output := range outputs {
		if !media.ValidAnonymousResultURL(output.Reference) {
			return ErrEvidence
		}
		if len(output.Bytes) > 0 {
			if s.ResultAssets == nil {
				return ErrEvidence
			}
			asset, _, err := s.ResultAssets.DescribeResultURL(ctx, owner, job, output.Reference)
			if err != nil {
				return err
			}
			if o.Expires == nil || asset.ExpiresAt.Before(*o.Expires) {
				expiry := asset.ExpiresAt
				o.Expires = &expiry
			}
		}
		links = append(links, output.Reference)
	}
	o.Reference = links[0]
	o.DirectURLs = links
	o.URLDelivered = true
	return nil
}

func xiaoxiaoImageURLs(d dispatchRecord, o observedGeneration, now time.Time) []string {
	if d.Scope != models.XiaoxiaoCatalogScope || (d.Capability != "image_generation" && d.Capability != "image_edit") ||
		!d.Downloadable || o.OperatorConfirmed || o.ImageCachePending || !o.URLDelivered ||
		o.Expires == nil || !o.Expires.After(now) || len(o.DirectURLs) == 0 || len(o.DirectURLs) > 16 || o.Reference != o.DirectURLs[0] {
		return nil
	}
	for _, link := range o.DirectURLs {
		if !media.ValidAnonymousResultURL(link) {
			return nil
		}
	}
	return o.DirectURLs
}

func (o *observedGeneration) setHostedImages(links []string, expiry time.Time) {
	o.ImageCachePending = false
	o.ImageSources = nil
	o.HostedImages = links
	o.Reference = links[0]
	o.HostedURL = links[0]
	o.HostedExpires = &expiry
	o.Expires = &expiry
	o.URLDelivered = true
}

// fetchVerifiedImage hedges a slow download. Only a fully downloaded, validated
// image wins. Cancellation stops the other requests as soon as a winner exists.
func fetchVerifiedImage(ctx context.Context, source string, fetch func(context.Context, string) ([]byte, error)) ([]byte, string, error) {
	// The official Xiaoxiao reader owns probing and retries. Avoid nesting
	// five independent probes around its own bounded stream selection.
	if u, err := url.Parse(source); err == nil && u.Scheme == "https" && u.Host == "xiaoxiao.lat" && u.User == nil {
		data, err := fetch(ctx, source)
		if err != nil {
			return nil, "", err
		}
		mime, err := media.ValidateImage(data)
		return data, mime, err
	}
	work, cancel := context.WithCancel(ctx)
	defer cancel()
	type result struct {
		data []byte
		mime string
		err  error
	}
	results := make(chan result, imageFetchConcurrency)
	started, finished := 0, 0
	launch := func() {
		started++
		primary := started == 1
		go func() {
			attempt, stop := context.WithTimeout(work, 15*time.Second)
			defer stop()
			if !primary {
				// Hedged downloads transfer the same bytes; report only the
				// primary attempt until a verified result is selected.
				attempt = media.WithDownloadProgress(attempt, nil)
			}
			select {
			case imageFetchSlots <- struct{}{}:
				defer func() { <-imageFetchSlots }()
			case <-attempt.Done():
				results <- result{err: attempt.Err()}
				return
			}
			data, err := fetch(attempt, source)
			var mime string
			if err == nil {
				mime, err = media.ValidateImage(data)
			}
			results <- result{data, mime, err}
		}()
	}
	launch()
	timer := time.NewTimer(350 * time.Millisecond)
	defer timer.Stop()
	var last error
	for {
		select {
		case <-work.Done():
			return nil, "", work.Err()
		case r := <-results:
			finished++
			if r.err == nil {
				return r.data, r.mime, nil
			}
			last = r.err
			if started < imageFetchConcurrency {
				launch()
				if !timer.Stop() {
					select {
					case <-timer.C:
					default:
					}
				}
				timer.Reset(350 * time.Millisecond)
			}
			if finished == started && started == imageFetchConcurrency {
				return nil, "", last
			}
		case <-timer.C:
			if started < imageFetchConcurrency {
				launch()
				timer.Reset(350 * time.Millisecond)
			}
		}
	}
}

// finishImageCache commits the hosted references only if the same pending
// observation is still current. Billing and ownership remain on the original job.
func (s *Service) finishImageCache(ctx context.Context, owner string, d dispatchRecord) (dispatchRecord, error) {
	var o observedGeneration
	if err := json.Unmarshal(d.Observation, &o); err != nil || !o.ImageCachePending || len(o.ImageSources) == 0 {
		return d, ErrEvidence
	}
	contract, _, err := readContract(d)
	if err != nil {
		return d, err
	}
	clients, ok := s.upstreamClients(d.Scope)
	if !ok {
		return d, ErrServiceUnavailable
	}
	o, err = s.finishPendingImageCache(ctx, owner, d, o, contract, clients)
	if err != nil {
		return d, err
	}
	d.Observation, _ = json.Marshal(o)
	d.Downloadable = o.Expires != nil && o.Expires.After(time.Now())
	return d, nil
}

func (s *Service) finishPendingImageCache(ctx context.Context, owner string, d dispatchRecord, o observedGeneration, contract dispatchContract, clients UpstreamClients) (observedGeneration, error) {
	pending, err := json.Marshal(o)
	if err != nil {
		return o, err
	}
	d.Observation = pending
	if d.Scope == models.XiaoxiaoCatalogScope {
		// Older pending jobs may still contain supplier URLs. Finish their
		// delivery without downloading those files.
		var remote bool
		var assetExpiry time.Time
		for _, source := range o.ImageSources {
			if asset, _, err := s.ResultAssets.DescribeResultURL(ctx, owner, d.JobID, source); err == nil {
				if assetExpiry.IsZero() || asset.ExpiresAt.Before(assetExpiry) {
					assetExpiry = asset.ExpiresAt
				}
			} else {
				if !media.ValidAnonymousResultURL(source) {
					return o, ErrEvidence
				}
				remote = true
			}
		}
		if remote {
			o.DirectURLs = append([]string(nil), o.ImageSources...)
			o.Reference = o.DirectURLs[0]
			o.ImageSources = nil
			o.ImageCachePending = false
			o.URLDelivered = true
			err = s.updateDispatch(ctx, func(r repository) error {
				expiry, err := r.dispatchExpiry(ctx)
				if err != nil {
					return err
				}
				if !assetExpiry.IsZero() && assetExpiry.Before(expiry) {
					expiry = assetExpiry
				}
				o.Expires = &expiry
				raw, err := json.Marshal(o)
				if err != nil {
					return err
				}
				return r.completeImageCache(ctx, owner, d, raw, o.Reference, expiry)
			})
			return o, err
		}
	}
	links, expiry, err := s.cacheImageOutputs(ctx, owner, d.JobID, o.ImageSources, func(work context.Context, source string) ([]byte, error) {
		data, _, err := downloadBoundImage(work, d.Model, source, contract.ResultHosts, clients.Media)
		return data, err
	})
	if err != nil {
		return o, err
	}
	o.setHostedImages(links, expiry)
	raw, err := json.Marshal(o)
	if err != nil {
		return o, err
	}
	err = s.updateDispatch(ctx, func(r repository) error {
		return r.completeImageCache(ctx, owner, d, raw, links[0], expiry)
	})
	return o, err
}

func imageSourcesJSON(raw []byte) []byte {
	var o observedGeneration
	_ = json.Unmarshal(raw, &o)
	b, _ := json.Marshal(o.ImageSources)
	return b
}

func imageCacheField(index int, source string) string {
	digest := sha256.Sum256([]byte(source))
	return fmt.Sprintf("image-cache:%d:%x", index, digest)
}
