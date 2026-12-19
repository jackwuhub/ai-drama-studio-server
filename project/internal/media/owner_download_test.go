package media

import (
	"bytes"
	"context"
	"errors"
	"net/http"
	"sync/atomic"
	"testing"

	"ai-drama-studio-server/internal/jobs"
)

type fakeMediaLookup struct {
	owner, job       string
	result           jobs.MediaResult
	err              error
	calls            int
	expireAfterFirst bool
}

func (f *fakeMediaLookup) LookupMedia(_ context.Context, owner, job string) (jobs.MediaResult, error) {
	f.calls++
	if owner != f.owner || job != f.job || f.err != nil || f.expireAfterFirst && f.calls > 1 {
		return jobs.MediaResult{}, jobs.ErrNotFound
	}
	return f.result, nil
}

func TestOwnerDownloaderTrustedSnapshotAndEarlyDenial(t *testing.T) {
	const owner = "11111111-1111-1111-1111-111111111111"
	const job = "22222222-2222-2222-2222-222222222222"
	data := fixturePNG(t)
	var requests atomic.Int32
	s := testServer(t, func(w http.ResponseWriter, _ *http.Request) {
		requests.Add(1)
		w.Header().Set("Content-Type", "image/png")
		_, _ = w.Write(data)
	})
	defer s.Close()
	d, dnsCalls := testDownloader(t, s, "example.com")
	f := &fakeMediaLookup{owner: owner, job: job, result: jobs.MediaResult{
		Reference: "https://example.com/result", PublicModelID: "image-v1", Capability: "image_edit",
	}}
	composer := &OwnerDownloader{lookup: f, downloader: d}

	got, typ, err := composer.Download(context.Background(), owner, job)
	if err != nil || !bytes.Equal(got, data) || typ != "image/png" || requests.Load() != 1 || *dnsCalls != 1 {
		t.Fatalf("approved owner result: type=%q requests=%d dns=%d err=%v", typ, requests.Load(), *dnsCalls, err)
	}

	tests := []struct {
		name, caller, reference, model, capability string
		expired                                    bool
	}{
		{name: "foreign owner", caller: "33333333-3333-3333-3333-333333333333", reference: "https://example.com/result", model: "image-v1", capability: "image_edit"},
		{name: "expired", caller: owner, reference: "https://example.com/result", model: "image-v1", capability: "image_edit", expired: true},
		{name: "unknown model", caller: owner, reference: "https://example.com/result", model: "unreviewed-v1", capability: "image_edit"},
		{name: "wrong capability", caller: owner, reference: "https://example.com/result", model: "image-v1", capability: "video_generation"},
		{name: "unknown capability", caller: owner, reference: "https://example.com/result", model: "image-v1", capability: "text_generation"},
		{name: "external origin", caller: owner, reference: "https://evil.example.org/result", model: "image-v1", capability: "image_edit"},
		{name: "url authority confusion", caller: owner, reference: "https://example.com@evil.example.org/result", model: "image-v1", capability: "image_edit"},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			beforeDNS, beforeHTTP := *dnsCalls, requests.Load()
			f.result = jobs.MediaResult{Reference: tc.reference, PublicModelID: tc.model, Capability: tc.capability}
			if tc.expired {
				f.err = errors.New("expired")
			} else {
				f.err = nil
			}
			_, _, err := composer.Download(context.Background(), tc.caller, job)
			if err == nil || *dnsCalls != beforeDNS || requests.Load() != beforeHTTP {
				t.Fatalf("denial err=%v dns=%d->%d HTTP=%d->%d", err, beforeDNS, *dnsCalls, beforeHTTP, requests.Load())
			}
		})
	}
}

func TestOwnerDownloaderSizeBoundary(t *testing.T) {
	const owner = "11111111-1111-1111-1111-111111111111"
	const job = "22222222-2222-2222-2222-222222222222"
	var requests atomic.Int32
	s := testServer(t, func(w http.ResponseWriter, _ *http.Request) {
		requests.Add(1)
		w.Header().Set("Content-Type", "image/png")
		w.Header().Set("Content-Length", "104857601")
		w.WriteHeader(http.StatusOK)
	})
	defer s.Close()
	d, _ := testDownloader(t, s, "example.com")
	composer := &OwnerDownloader{lookup: &fakeMediaLookup{owner: owner, job: job, result: jobs.MediaResult{
		Reference: "https://example.com/oversized", PublicModelID: "image-v1", Capability: "image_edit",
	}}, downloader: d}
	_, _, err := composer.Download(context.Background(), owner, job)
	if err == nil || requests.Load() != 1 {
		t.Fatalf("oversized response err=%v requests=%d", err, requests.Load())
	}
}

func TestOwnerDownloaderRechecksExpiryAfterRemoteResponse(t *testing.T) {
	const owner = "11111111-1111-1111-1111-111111111111"
	const job = "22222222-2222-2222-2222-222222222222"
	data := fixturePNG(t)
	s := testServer(t, func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "image/png")
		_, _ = w.Write(data)
	})
	defer s.Close()
	d, _ := testDownloader(t, s, "example.com")
	lookup := &fakeMediaLookup{owner: owner, job: job, result: jobs.MediaResult{
		Reference: "https://example.com/result", PublicModelID: "image-v1", Capability: "image_edit",
	}}
	composition := &OwnerDownloader{lookup: lookup, downloader: d}
	if _, _, err := composition.Download(context.Background(), owner, job); err != nil || lookup.calls != 2 {
		t.Fatalf("expected owner and expiry recheck, calls=%d err=%v", lookup.calls, err)
	}
	lookup.calls = 0
	lookup.expireAfterFirst = true
	if data, _, err := composition.Download(context.Background(), owner, job); err == nil || len(data) != 0 || lookup.calls != 2 {
		t.Fatalf("expired after fetch should return no bytes, calls=%d err=%v", lookup.calls, err)
	}
}
