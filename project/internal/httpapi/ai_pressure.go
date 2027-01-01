package httpapi

import (
	"context"
	"errors"
	"io"
	"net/http"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"ai-drama-studio-server/internal/requestoutcome"
	"ai-drama-studio-server/internal/workermetrics"
	"github.com/gin-gonic/gin"
)

const pressureStep = 5 * time.Second
const pressureSlots = 60

var latencyBounds = [...]int{25, 50, 100, 200, 350, 500, 750, 1000, 1500, 2000, 3000, 5000, 8000, 12000, 20000, 30000, 45000, 60000, 90000, 120000, 180000, 300000, 600000}

type pressureBucket struct {
	peak, started, completed, timedOut, failed int
	latency                                    [len(latencyBounds) + 1]int
	maxMS                                      int
}

type aiPressure struct {
	mu      sync.Mutex
	active  [3]int
	latest  time.Time
	filled  int
	index   int
	buckets [pressureSlots]pressureBucket
}

type pressureActive struct {
	Text  int `json:"text"`
	Image int `json:"image"`
	Video int `json:"video"`
	Total int `json:"total"`
}

type pressurePoint struct {
	Time     time.Time `json:"time"`
	Active   int       `json:"active"`
	Requests int       `json:"requests"`
}

type pressureSnapshot struct {
	Scope       string          `json:"scope"`
	SampledAt   time.Time       `json:"sampled_at"`
	Active      pressureActive  `json:"active"`
	Peak        int             `json:"peak"`
	Requests    int             `json:"requests"`
	P95MS       *int            `json:"p95_ms,omitempty"`
	TimeoutRate *float64        `json:"timeout_rate,omitempty"`
	FailureRate *float64        `json:"failure_rate,omitempty"`
	Completed   int             `json:"completed"`
	Failed      int             `json:"failed"`
	TimedOut    int             `json:"timed_out"`
	Trend       []pressurePoint `json:"trend"`
}

func newAIPressure(now time.Time) *aiPressure {
	return &aiPressure{latest: now.Truncate(pressureStep), filled: 1}
}

// APIPressure keeps the two HTTP boundaries separate from generation concurrency.
type APIPressure struct{ downstream, upstream *aiPressure }

func NewAPIPressure() *APIPressure {
	now := time.Now()
	return &APIPressure{newAIPressure(now), newAIPressure(now)}
}

func (s *APIPressure) downstreamMiddleware(c *gin.Context) {
	path := c.FullPath()
	if c.Request.Method == http.MethodOptions || !(strings.HasPrefix(path, "/v1/") || strings.HasPrefix(path, "/v1beta/") || strings.HasPrefix(path, "/api/v1/") && !strings.HasPrefix(path, "/api/v1/admin/")) {
		c.Next()
		return
	}
	started := time.Now()
	c.Request = c.Request.WithContext(requestoutcome.WithTracking(c.Request.Context()))
	s.downstream.begin(0, started)
	defer func() {
		status, err := c.Writer.Status(), c.Request.Context().Err()
		s.downstream.end(0, started, time.Now(), pressureTimeout(status, err),
			pressureFailure(status, err) || requestoutcome.DeliveryFailed(c.Request.Context()))
	}()
	c.Next()
}

type pressureTransport struct {
	next  http.RoundTripper
	meter *aiPressure
}

func (s *APIPressure) WrapUpstream(next http.RoundTripper) http.RoundTripper {
	return pressureTransport{next, s.upstream}
}

func (t pressureTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	started := time.Now()
	t.meter.begin(0, started)
	res, err := t.next.RoundTrip(req)
	status := 0
	if res != nil {
		status = res.StatusCode
		if status == http.StatusTooManyRequests {
			workermetrics.ObserveRateLimit(req.Context())
		}
	}
	finish := func(err error, incomplete bool) {
		ctxErr := req.Context().Err()
		t.meter.end(0, started, time.Now(), pressureTimeout(status, err) || pressureTimeout(status, ctxErr),
			incomplete || pressureFailure(status, err) || ctxErr != nil)
	}
	if err != nil || res == nil || res.Body == nil || res.Body == http.NoBody {
		finish(err, res == nil)
	} else {
		res.Body = &pressureBody{ReadCloser: res.Body, finish: finish}
	}
	return res, err
}

type pressureBody struct {
	io.ReadCloser
	once       sync.Once
	finish     func(error, bool)
	incomplete atomic.Bool
	timedOut   atomic.Bool
}

func (b *pressureBody) Read(p []byte) (int, error) {
	n, err := b.ReadCloser.Read(p)
	if err != nil && err != io.EOF {
		b.incomplete.Store(true)
		b.timedOut.Store(pressureTimeout(0, err))
	}
	return n, err
}

// Protocol readers can detect a missing terminal event even after a clean EOF.
func (b *pressureBody) MarkIncompleteResponse() { b.incomplete.Store(true) }

func (b *pressureBody) Close() error {
	err := b.ReadCloser.Close()
	b.once.Do(func() {
		if b.timedOut.Load() {
			b.finish(context.DeadlineExceeded, true)
		} else {
			b.finish(err, b.incomplete.Load())
		}
	})
	return err
}

func pressureFailure(status int, err error) bool {
	return status >= 500 || status == http.StatusTooManyRequests || status == http.StatusRequestTimeout || err != nil
}

func pressureTimeout(status int, err error) bool {
	var timeout interface{ Timeout() bool }
	return status == http.StatusGatewayTimeout || status == http.StatusRequestTimeout || errors.Is(err, context.DeadlineExceeded) || errors.As(err, &timeout) && timeout.Timeout()
}

func (s *aiPressure) total() int { return s.active[0] + s.active[1] + s.active[2] }

// Called under the lock. Between events the number of active requests is constant.
func (s *aiPressure) advance(now time.Time) *pressureBucket {
	steps := int(now.Truncate(pressureStep).Sub(s.latest) / pressureStep)
	if steps > 0 {
		s.latest = now.Truncate(pressureStep)
		for i := 0; i < min(steps, pressureSlots); i++ {
			s.index = (s.index + 1) % pressureSlots
			s.buckets[s.index] = pressureBucket{peak: s.total()}
		}
		s.filled = min(s.filled+steps, pressureSlots)
	}
	return &s.buckets[s.index]
}

func (s *aiPressure) begin(kind int, now time.Time) {
	s.mu.Lock()
	defer s.mu.Unlock()
	b := s.advance(now)
	s.active[kind]++
	b.started++
	b.peak = max(b.peak, s.total())
}

func (s *aiPressure) end(kind int, started, now time.Time, timeout, failed bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	b := s.advance(now)
	s.active[kind]--
	b.completed++
	if timeout {
		b.timedOut++
	}
	if failed || timeout {
		b.failed++
	}
	ms := max(0, int(now.Sub(started).Milliseconds()))
	b.maxMS = max(b.maxMS, ms)
	i := 0
	for i < len(latencyBounds) && ms > latencyBounds[i] {
		i++
	}
	b.latency[i]++
}

func (s *aiPressure) snapshot(now time.Time) pressureSnapshot {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.advance(now)
	r := pressureSnapshot{Scope: "local_process", SampledAt: now.UTC(), Active: pressureActive{s.active[0], s.active[1], s.active[2], s.total()}, Trend: make([]pressurePoint, 0, s.filled)}
	var histogram [len(latencyBounds) + 1]int
	var completed, timeouts, failures, maxMS int
	for offset := s.filled - 1; offset >= 0; offset-- {
		b := &s.buckets[(s.index+pressureSlots-offset)%pressureSlots]
		r.Trend = append(r.Trend, pressurePoint{s.latest.Add(-time.Duration(offset) * pressureStep).UTC(), b.peak, b.started})
		r.Peak = max(r.Peak, b.peak)
		r.Requests += b.started
		completed += b.completed
		timeouts += b.timedOut
		failures += b.failed
		maxMS = max(maxMS, b.maxMS)
		for i, n := range b.latency {
			histogram[i] += n
		}
	}
	if completed > 0 {
		rate := float64(timeouts) / float64(completed)
		r.TimeoutRate = &rate
		failureRate := float64(failures) / float64(completed)
		r.FailureRate = &failureRate
	}
	r.Completed, r.Failed, r.TimedOut = completed, failures, timeouts
	if completed >= 5 {
		rank := completed - completed/20
		for i, n := range histogram {
			rank -= n
			if rank <= 0 {
				ms := maxMS
				if i < len(latencyBounds) {
					ms = min(ms, latencyBounds[i])
				}
				r.P95MS = &ms
				break
			}
		}
	}
	return r
}

const aiPressureContextKey = "ai-interface-pressure"

func registerAIPressureRoute(admin *gin.RouterGroup, s *aiPressure, traffic ...*APIPressure) {
	admin.GET("/overview/ai-pressure", func(c *gin.Context) {
		c.Header("Cache-Control", "no-store")
		now := time.Now()
		if len(traffic) > 0 && traffic[0] != nil {
			c.JSON(http.StatusOK, struct {
				pressureSnapshot
				Downstream pressureSnapshot `json:"downstream"`
				Upstream   pressureSnapshot `json:"upstream"`
			}{s.snapshot(now), traffic[0].downstream.snapshot(now), traffic[0].upstream.snapshot(now)})
			return
		}
		c.JSON(http.StatusOK, s.snapshot(now))
	})
}

func (s *aiPressure) middleware(c *gin.Context) {
	c.Set(aiPressureContextKey, s)
	c.Next()
}

// Call once a request's generation capability is known. Task polling and
// operator probes do not go through these entry points.
func trackAIRequest(c *gin.Context, capability string) func() {
	value, exists := c.Get(aiPressureContextKey)
	s, ok := value.(*aiPressure)
	if !exists || !ok {
		return func() {}
	}
	var kind int
	switch capability {
	case "text":
		kind = 0
	case "image_generation", "image_edit":
		kind = 1
	case "video_generation":
		kind = 2
	default:
		return func() {}
	}
	started := time.Now()
	s.begin(kind, started)
	return func() {
		status := c.Writer.Status()
		timeout := pressureTimeout(status, c.Request.Context().Err())
		s.end(kind, started, time.Now(), timeout, pressureFailure(status, c.Request.Context().Err()))
	}
}
