package generation

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"sync"
	"time"

	"ai-drama-studio-server/internal/media"
	"ai-drama-studio-server/internal/tempassets"
	"ai-drama-studio-server/internal/upstreammedia"
	"ai-drama-studio-server/internal/xiaoxiao"
)

const maxCachedImageBatch = 64 << 20
const imageFetchConcurrency = 5

type backgroundImageCacheKey struct{}

type imageCacheFailure struct {
	stage string
	cause error
}

func (e imageCacheFailure) Error() string { return "image cache " + e.stage + " failed" }
func (e imageCacheFailure) Unwrap() error { return e.cause }

func logImageCacheFailure(ctx context.Context, job string, err error, elapsed time.Duration) {
	stage, reason := "unknown", "failed"
	var phase imageCacheFailure
	if errors.As(err, &phase) {
		stage = phase.stage
	}
	switch {
	case errors.Is(err, context.DeadlineExceeded):
		reason = "timeout"
	case errors.Is(err, context.Canceled):
		reason = "canceled"
	case errors.Is(err, tempassets.ErrQuota):
		reason = "storage_quota"
	case errors.Is(err, tempassets.ErrUnavailable):
		reason = "storage_unavailable"
	case errors.Is(err, xiaoxiao.ErrTransport):
		reason = "upstream_transport"
	case errors.Is(err, xiaoxiao.ErrResponse):
		reason = "upstream_response_rejected"
	case errors.Is(err, media.ErrDenied):
		reason = "media_rejected"
	case errors.Is(err, ErrTransition):
		reason = "state_changed"
	}
	// Error values may contain upstream URLs or SQL data; log only safe classes.
	slog.WarnContext(ctx, "image cache attempt deferred", "job_id", job, "stage", stage, "reason", reason, "elapsed_ms", elapsed.Milliseconds())
}

// Bound concurrent upstream image requests across all jobs on this process.
var imageFetchSlots = make(chan struct{}, 8)

// cacheImageOutputs validates every image before publishing any new links.
// Existing platform links can be reused (including decoded base64 outputs).
func (s *Service) cacheImageOutputs(ctx context.Context, owner, job string, sources []string, fetch func(context.Context, string) ([]byte, error)) (_ []string, _ time.Time, resultErr error) {
	if s.ResultAssets == nil || len(sources) == 0 || len(sources) > 16 {
		return nil, time.Time{}, imageCacheFailure{"preflight", tempassets.ErrUnavailable}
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
					fail(imageCacheFailure{"validate", e})
					return
				}
				links[i] = source
				reporter.update(i, int64(len(b)), int64(len(b)))
				_ = m
				return
			}
			if fetch == nil {
				fail(imageCacheFailure{"download", ErrEvidence})
				return
			}
			var err error
			transfer := media.WithDownloadProgress(work, func(downloaded, total int64) { reporter.update(i, downloaded, total) })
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
		return nil, time.Time{}, imageCacheFailure{"download", err}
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
			return nil, time.Time{}, imageCacheFailure{"validate", ErrEvidence}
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
				return nil, time.Time{}, imageCacheFailure{"storage", err}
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
			return nil, time.Time{}, imageCacheFailure{"storage", err}
		}
		for n, asset := range assets {
			links[indices[n]] = asset.URL
			if expiry.IsZero() || asset.ExpiresAt.Before(expiry) {
				expiry = asset.ExpiresAt
			}
		}
	}
	if expiry.IsZero() {
		return nil, time.Time{}, imageCacheFailure{"storage", tempassets.ErrUnavailable}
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
	work, cancel := context.WithCancel(ctx)
	defer cancel()
	concurrency, timeout, hedge := imageFetchConcurrency, 15*time.Second, 350*time.Millisecond
	if background, _ := ctx.Value(backgroundImageCacheKey{}).(bool); background {
		// A slow CDN body can be healthy for much longer than the synchronous
		// API budget. Avoid opening five duplicate downloads on every retry.
		concurrency, timeout, hedge = 2, 150*time.Second, 3*time.Second
	}
	type result struct {
		data []byte
		mime string
		err  error
	}
	results := make(chan result, concurrency)
	started, finished := 0, 0
	launch := func() {
		started++
		primary := started == 1
		go func() {
			select {
			case imageFetchSlots <- struct{}{}:
				defer func() { <-imageFetchSlots }()
			case <-work.Done():
				results <- result{err: imageCacheFailure{"download", work.Err()}}
				return
			}
			// Waiting for a shared slot must not consume the transfer budget.
			attempt, stop := context.WithTimeout(work, timeout)
			defer stop()
			if !primary {
				// Do not count the same bytes from both attempts.
				attempt = media.WithDownloadProgress(attempt, nil)
			}
			data, err := fetch(attempt, source)
			var mime string
			if err != nil {
				var phase imageCacheFailure
				if !errors.As(err, &phase) {
					err = imageCacheFailure{"download", errors.Join(err, attempt.Err())}
				}
			} else {
				mime, err = media.ValidateImage(data)
				if err != nil {
					err = imageCacheFailure{"validate", err}
				}
			}
			results <- result{data, mime, err}
		}()
	}
	launch()
	timer := time.NewTimer(hedge)
	defer timer.Stop()
	var last error
	for {
		select {
		case <-work.Done():
			return nil, "", imageCacheFailure{"download", work.Err()}
		case r := <-results:
			finished++
			if r.err == nil {
				return r.data, r.mime, nil
			}
			last = r.err
			if started < concurrency {
				launch()
				if !timer.Stop() {
					select {
					case <-timer.C:
					default:
					}
				}
				timer.Reset(hedge)
			}
			if finished == started && started == concurrency {
				return nil, "", last
			}
		case <-timer.C:
			if started < concurrency {
				launch()
				timer.Reset(hedge)
			}
		}
	}
}

// finishImageCache commits the hosted references only if the same pending
// observation is still current. Billing and ownership remain on the original job.
func (s *Service) finishImageCache(ctx context.Context, owner string, d dispatchRecord) (_ dispatchRecord, resultErr error) {
	started := time.Now()
	defer func() {
		if resultErr != nil {
			logImageCacheFailure(ctx, d.JobID, resultErr, time.Since(started))
		} else {
			slog.InfoContext(ctx, "image cache delivered", "job_id", d.JobID, "elapsed_ms", time.Since(started).Milliseconds())
		}
	}()
	var o observedGeneration
	if err := json.Unmarshal(d.Observation, &o); err != nil || !o.ImageCachePending || len(o.ImageSources) == 0 {
		return d, imageCacheFailure{"observation", ErrEvidence}
	}
	contract, _, err := readContract(d)
	if err != nil {
		return d, imageCacheFailure{"contract", err}
	}
	clients, ok := s.upstreamClients(d.Scope)
	if !ok {
		return d, imageCacheFailure{"client", ErrServiceUnavailable}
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
	links, expiry, err := s.cacheImageOutputs(ctx, owner, d.JobID, o.ImageSources, func(work context.Context, source string) ([]byte, error) {
		data, _, err := downloadBoundImage(work, d.Model, source, contract.ResultHosts, clients.Media)
		if errors.Is(err, xiaoxiao.ErrImageResultValidation) {
			err = imageCacheFailure{"validate", err}
		}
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
	if err != nil {
		return o, imageCacheFailure{"persist", err}
	}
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
