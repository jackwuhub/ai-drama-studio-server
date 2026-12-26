package generation

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"path/filepath"
	"testing"
	"time"

	"ai-drama-studio-server/internal/tempassets"
	"ai-drama-studio-server/internal/upstreammedia"
)

func TestHostVideoRetriesAndPublishesOnlyValidatedFile(t *testing.T) {
	inputs, err := tempassets.New(tempassets.Config{Dir: filepath.Join(t.TempDir(), "assets"), PublicOrigin: "https://assets.example.com", Secret: bytes.Repeat([]byte("k"), 32)})
	if err != nil {
		t.Fatal(err)
	}
	results, err := inputs.NewResultStore()
	if err != nil {
		t.Fatal(err)
	}
	s := Service{ResultAssets: results}
	video := testProbeMP4()
	o := observedGeneration{Reference: "xiaoxiao-video:task"}
	attempts := 0
	err = s.hostVideoResult(t.Context(), testUser, testJob, &o, func(context.Context) ([]byte, error) {
		attempts++
		switch attempts {
		case 1:
			return nil, errors.New("temporary failure")
		case 2:
			return video[:12], nil
		default:
			return video, nil
		}
	})
	if err != nil || attempts != 3 || o.HostedExpires == nil || o.Reference != "xiaoxiao-video:task" {
		t.Fatalf("hosting failed after %d attempts: %v", attempts, err)
	}
	if remaining := time.Until(*o.HostedExpires); remaining < 59*time.Minute || remaining > time.Hour {
		t.Fatalf("unexpected retention %v", remaining)
	}
	data, mime, err := results.ReadResult(o.HostedURL)
	if err != nil || mime != "video/mp4" || !bytes.Equal(data, video) {
		t.Fatalf("stored video mismatch: %v", err)
	}
	raw, _ := json.Marshal(o)
	response := (dispatchRecord{Capability: "video_generation", Downloadable: true, Observation: raw}).result(false)
	if response.VideoURL != o.HostedURL {
		t.Fatal("video link not published")
	}
}

func TestHostVideoFailureDoesNotPublish(t *testing.T) {
	s := Service{}
	o := observedGeneration{}
	called := false
	err := s.hostVideoResult(t.Context(), testUser, testJob, &o, func(context.Context) ([]byte, error) {
		called = true
		return nil, nil
	})
	if !errors.Is(err, tempassets.ErrUnavailable) || called || o.HostedURL != "" {
		t.Fatal("unavailable storage must not publish a video")
	}
}

func TestHostVideoRetriesAcrossScansAndReusesStoredResult(t *testing.T) {
	inputs, err := tempassets.New(tempassets.Config{Dir: filepath.Join(t.TempDir(), "assets"), PublicOrigin: "https://assets.example.com", Secret: bytes.Repeat([]byte("k"), 32)})
	if err != nil {
		t.Fatal(err)
	}
	results, err := inputs.NewResultStore()
	if err != nil {
		t.Fatal(err)
	}
	s := Service{ResultAssets: results}
	o := observedGeneration{Reference: "xiaoxiao-video:task"}
	attempts := 0
	fetch := func(context.Context) ([]byte, error) {
		attempts++
		if attempts <= 3 {
			return nil, errors.New("temporary failure")
		}
		return testProbeMP4(), nil
	}
	if err := s.hostVideoResult(t.Context(), testUser, testJob, &o, fetch); err == nil || o.HostedURL != "" {
		t.Fatal("failed scan must leave result unpublished")
	}
	if err := s.hostVideoResult(t.Context(), testUser, testJob, &o, fetch); err != nil || attempts != 4 || o.HostedURL == "" {
		t.Fatalf("next scan did not recover: attempts=%d err=%v", attempts, err)
	}
	original := o.HostedURL
	o = observedGeneration{Reference: o.Reference}
	if err := s.hostVideoResult(t.Context(), testUser, testJob, &o, fetch); err != nil || attempts != 4 || o.HostedURL != original {
		t.Fatalf("stored result not reused: attempts=%d err=%v", attempts, err)
	}
}

func TestHostVideoStopsOnExplicitExpiry(t *testing.T) {
	inputs, err := tempassets.New(tempassets.Config{Dir: filepath.Join(t.TempDir(), "assets"), PublicOrigin: "https://assets.example.com", Secret: bytes.Repeat([]byte("k"), 32)})
	if err != nil {
		t.Fatal(err)
	}
	results, err := inputs.NewResultStore()
	if err != nil {
		t.Fatal(err)
	}
	s := Service{ResultAssets: results}
	o := observedGeneration{}
	attempts := 0
	err = s.hostVideoResult(t.Context(), testUser, testJob, &o, func(context.Context) ([]byte, error) {
		attempts++
		return nil, upstreammedia.ErrVideoResultExpired
	})
	if !errors.Is(err, upstreammedia.ErrVideoResultExpired) || attempts != 1 || o.HostedURL != "" {
		t.Fatalf("expired result retried or published: attempts=%d err=%v", attempts, err)
	}
}
