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
	"os"
	"os/exec"
	"regexp"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"ai-drama-studio-server/internal/media"
	"ai-drama-studio-server/internal/models"
	"ai-drama-studio-server/internal/tempassets"
	"ai-drama-studio-server/internal/xiaoxiao"
)

// Explicit paid probe. No generation is retried. The key is read from stdin.
func TestLiveVideoCacheProbe(t *testing.T) {
	if os.Getenv("LIVE_VIDEO_CACHE_PROBE") != "1" {
		t.Skip("explicit live probe only")
	}
	line, err := bufio.NewReader(os.Stdin).ReadString('\n')
	if err != nil {
		t.Fatal("key input unavailable")
	}
	key := strings.TrimSpace(line)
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
	hosts, err := models.XiaoxiaoResultHosts()
	if err != nil {
		t.Fatal("media host configuration unavailable")
	}
	var nonce [16]byte
	if _, err := rand.Read(nonce[:]); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 12*time.Minute)
	defer cancel()
	started := time.Now()
	job := os.Getenv("LIVE_VIDEO_REUSE_JOB")
	if job == "" {
		client := &http.Client{Timeout: 60 * time.Second, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
		req, err := http.NewRequestWithContext(ctx, "POST", "https://api.yuchuangworks.com/v1/videos", bytes.NewBufferString(`{"model":"seedance-2.0-mini","prompt":"A red ceramic teacup on a white table, slow camera push in","seconds":4,"resolution":"480p","aspect_ratio":"16:9"}`))
		if err != nil {
			t.Fatal("request construction failed")
		}
		req.Header.Set("Authorization", "Bearer "+key)
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("Idempotency-Key", "cache-probe-"+hex.EncodeToString(nonce[:]))
		resp, err := client.Do(req)
		if err != nil {
			t.Fatal("submission outcome unknown; do not resubmit")
		}
		raw, err := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
		resp.Body.Close()
		if err != nil {
			t.Fatal("response read failed; do not resubmit")
		}
		var output struct {
			ID     string `json:"id"`
			TaskID string `json:"task_id"`
		}
		_ = json.Unmarshal(raw, &output)
		job = resp.Header.Get("X-Generation-Job-Id")
		if job == "" {
			job = output.ID
		}
		if job == "" {
			job = output.TaskID
		}
		fmt.Printf("platform_post status=%d elapsed_ms=%d job_id=%s\n", resp.StatusCode, time.Since(started).Milliseconds(), job)
		if resp.StatusCode >= 300 || !regexp.MustCompile(`^[a-f0-9]{8}-[a-f0-9]{4}-[a-f0-9]{4}-[a-f0-9]{4}-[a-f0-9]{12}$`).MatchString(job) {
			t.Fatal("submission rejected or task ID unavailable; do not resubmit")
		}
	} else {
		if !regexp.MustCompile(`^[a-f0-9]{8}-[a-f0-9]{4}-[a-f0-9]{4}-[a-f0-9]{4}-[a-f0-9]{12}$`).MatchString(job) {
			t.Fatal("invalid existing job ID")
		}
		fmt.Printf("reuse_job=%s no_submission=true\n", job)
	}
	// Read only the original upstream task ID from the existing platform job.
	var task string
	for task == "" {
		cmd := exec.CommandContext(ctx, "psql", "-X", "-qAt", "-v", "ON_ERROR_STOP=1", "-h", os.Getenv("DB_HOST"), "-p", os.Getenv("DB_PORT"), "-U", os.Getenv("DB_USER"), "-d", os.Getenv("DB_NAME"), "-c", "BEGIN READ ONLY; SELECT COALESCE(upstream_task_id,'') FROM public.generation_jobs WHERE id='"+job+"'::uuid; COMMIT;")
		cmd.Env = append(os.Environ(), "PGPASSWORD="+os.Getenv("DB_PASSWORD"), "PGSSLMODE="+os.Getenv("DB_TLS_MODE"))
		b, e := cmd.Output()
		if e != nil {
			t.Fatal("read-only task lookup failed; do not resubmit")
		}
		task = strings.TrimSpace(string(b))
		if task == "" {
			select {
			case <-ctx.Done():
				t.Fatal("task lookup timeout")
			case <-time.After(2 * time.Second):
			}
		}
	}
	polls := 0
	for {
		polls++
		state, e := provider.GetConfiguredVideoStatus(ctx, hosts, task)
		if e == nil && state.Status == "succeeded" {
			break
		}
		if e == nil && state.Status == "failed" {
			t.Fatal("upstream generation failed")
		}
		select {
		case <-ctx.Done():
			t.Fatal("generation polling timeout")
		case <-time.After(5 * time.Second):
		}
	}
	fmt.Printf("upstream_ready elapsed_ms=%d status_polls=%d\n", time.Since(started).Milliseconds(), polls)
	var samples, selections, attempts atomic.Int32
	observed := media.WithVideoProbeObserver(ctx, func(e media.VideoProbeEvent) {
		if e.Stage == "sample" {
			samples.Add(1)
		}
		if e.Stage == "selected" {
			selections.Add(1)
		}
		fmt.Printf("video_probe route=%d stage=%s bytes=%d elapsed_ms=%d bytes_per_second=%.0f\n", e.Route+1, e.Stage, e.Bytes, e.Elapsed.Milliseconds(), float64(e.Bytes)/max(e.Elapsed.Seconds(), 0.000001))
	})
	o := observedGeneration{Reference: "xiaoxiao-video:" + task}
	cacheStart := time.Now()
	s := Service{ResultAssets: store}
	owner := "00000000-0000-0000-0000-000000000001"
	if os.Getenv("LIVE_VIDEO_REUSE_JOB") != "" {
		owner = "00000000-0000-0000-0000-000000000002"
	}
	err = s.hostVideoResult(observed, owner, job, &o, func(work context.Context) ([]byte, error) {
		attempts.Add(1)
		return provider.GetConfiguredVideoContentProbed(work, hosts, task)
	})
	if err != nil || o.HostedURL == "" {
		t.Fatal("video cache failed; original job remains available")
	}
	fmt.Printf("video_cache elapsed_ms=%d total_elapsed_ms=%d probe_rounds=%d samples=%d selections=%d\n", time.Since(cacheStart).Milliseconds(), time.Since(started).Milliseconds(), attempts.Load(), samples.Load(), selections.Load())
	fmt.Printf("RESULT_URL=%s\n", o.HostedURL)
}

func TestLiveVideoStatusInspect(t *testing.T) {
	if os.Getenv("LIVE_VIDEO_STATUS_INSPECT") != "1" {
		t.Skip("explicit read-only probe only")
	}
	line, err := bufio.NewReader(os.Stdin).ReadString('\n')
	if err != nil {
		t.Fatal("task input unavailable")
	}
	p, err := xiaoxiao.NewFromEnv("XIAOXIAO_API_KEY")
	if err != nil {
		t.Fatal("provider configuration unavailable")
	}
	hosts, err := models.XiaoxiaoResultHosts()
	if err != nil {
		t.Fatal(err)
	}
	state, err := p.GetConfiguredVideoStatus(t.Context(), hosts, strings.TrimSpace(line))
	fmt.Printf("status=%q error=%v\n", state.Status, err)
}
