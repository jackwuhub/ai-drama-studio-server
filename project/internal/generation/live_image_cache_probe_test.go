package generation

import (
	"bufio"
	"bytes"
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"sync/atomic"
	"testing"
	"time"

	"ai-drama-studio-server/internal/tempassets"
	"ai-drama-studio-server/internal/xiaoxiao"
)

// Opt-in, paid integration probe. The platform key is read only from stdin.
// This test is compiled separately and never runs in the normal test suite.
func TestLiveImageCacheProbe(t *testing.T) {
	if os.Getenv("LIVE_IMAGE_CACHE_PROBE") != "1" {
		t.Skip("explicit live probe only")
	}
	line, err := bufio.NewReader(os.Stdin).ReadString('\n')
	if err != nil {
		t.Fatal("key input unavailable")
	}
	key := string(bytes.TrimSpace([]byte(line)))
	inputs, err := tempassets.FromEnv(os.Getenv)
	if err != nil || inputs == nil {
		t.Fatal("asset configuration unavailable")
	}
	store, err := inputs.NewResultStore()
	if err != nil {
		t.Fatal("result store unavailable")
	}
	provider, err := xiaoxiao.NewFromEnv("XIAOXIAO_API_KEY")
	if err != nil {
		t.Fatal("provider configuration unavailable")
	}
	var nonce [16]byte
	if _, err := rand.Read(nonce[:]); err != nil {
		t.Fatal(err)
	}
	idem := "cache-probe-" + hex.EncodeToString(nonce[:])
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Minute)
	defer cancel()
	client := &http.Client{Timeout: 4 * time.Minute, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	base := "https://api.yuchuangworks.com"
	started := time.Now()
	calls := 0
	call := func(method, path string, body []byte) (int, http.Header, []byte) {
		req, e := http.NewRequestWithContext(ctx, method, base+path, bytes.NewReader(body))
		if e != nil {
			t.Fatal("request construction failed")
		}
		req.Header.Set("Authorization", "Bearer "+key)
		if method == "POST" {
			req.Header.Set("Content-Type", "application/json")
			req.Header.Set("Idempotency-Key", idem)
		}
		calls++
		at := time.Now()
		resp, e := client.Do(req)
		if e != nil {
			t.Fatal("platform request failed; do not resubmit")
		}
		defer resp.Body.Close()
		b, e := io.ReadAll(io.LimitReader(resp.Body, 2<<20))
		fmt.Printf("platform method=%s status=%d elapsed_ms=%d bytes=%d\n", method, resp.StatusCode, time.Since(at).Milliseconds(), len(b))
		if e != nil {
			t.Fatal("response read failed")
		}
		return resp.StatusCode, resp.Header, b
	}
	status, h, body := call("POST", "/v1/images/generations", []byte(`{"model":"gpt-image-2","prompt":"A small red ceramic teacup on a plain white table","n":1,"quality":"standard","size":"1024x1024","response_format":"url"}`))
	job := h.Get("X-Generation-Job-Id")
	var out struct {
		TaskID string `json:"task_id"`
		Data   []struct {
			URL string `json:"url"`
		} `json:"data"`
	}
	if json.Unmarshal(body, &out) != nil {
		t.Fatal("invalid platform response")
	}
	if job == "" {
		job = out.TaskID
	}
	fmt.Printf("job_id=%s generation_elapsed_ms=%d\n", job, time.Since(started).Milliseconds())
	for status == 202 && job != "" {
		select {
		case <-ctx.Done():
			t.Fatal("poll timeout")
		case <-time.After(2 * time.Second):
		}
		status, _, body = call("GET", "/v1/images/generations/"+job, nil)
		out.Data = nil
		if json.Unmarshal(body, &out) != nil {
			t.Fatal("invalid poll response")
		}
	}
	if status != 200 || len(out.Data) == 0 || job == "" {
		t.Fatalf("generation not delivered status=%d", status)
	}
	source := out.Data[0].URL
	u, err := url.Parse(source)
	if err != nil || u.Scheme != "https" || u.Hostname() == "" {
		t.Fatal("invalid result URL")
	}
	var attempts atomic.Int32
	var active, peak atomic.Int32
	cacheStart := time.Now()
	s := Service{ResultAssets: store}
	links, expiry, err := s.cacheImageOutputs(ctx, "00000000-0000-0000-0000-000000000001", job, []string{source}, func(work context.Context, src string) ([]byte, error) {
		n := attempts.Add(1)
		a := active.Add(1)
		for old := peak.Load(); a > old && !peak.CompareAndSwap(old, a); old = peak.Load() {
		}
		defer active.Add(-1)
		t0 := time.Now()
		b, _, e := provider.DownloadImageResult(work, "live-probe", src, []string{u.Hostname()})
		elapsed := time.Since(t0)
		stage := "success"
		if e != nil {
			stage = "error"
			if work.Err() != nil {
				stage = "canceled"
			}
		}
		fmt.Printf("download_attempt=%d elapsed_ms=%d bytes=%d bytes_per_second=%.0f stage=%s\n", n, elapsed.Milliseconds(), len(b), float64(len(b))/max(elapsed.Seconds(), 0.000001), stage)
		return b, e
	})
	if err != nil || len(links) != 1 {
		t.Fatal("cache failed")
	}
	fmt.Printf("cache_elapsed_ms=%d total_elapsed_ms=%d platform_requests=%d download_requests=%d peak_download_concurrency=%d expires_at=%s\n", time.Since(cacheStart).Milliseconds(), time.Since(started).Milliseconds(), calls, attempts.Load(), peak.Load(), expiry.UTC().Format(time.RFC3339))
	fmt.Printf("RESULT_URL=%s\n", links[0])
}
