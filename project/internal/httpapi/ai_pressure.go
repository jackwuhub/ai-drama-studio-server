package httpapi

import (
	"context"
	"errors"
	"net/http"
	"sync"
	"time"

	"github.com/gin-gonic/gin"
)

const pressureStep = 5 * time.Second
const pressureSlots = 60

var latencyBounds = [...]int{25, 50, 100, 200, 350, 500, 750, 1000, 1500, 2000, 3000, 5000, 8000, 12000, 20000, 30000, 45000, 60000, 90000, 120000, 180000, 300000, 600000}

type pressureBucket struct {
	peak, started, completed, timedOut int
	latency                            [len(latencyBounds) + 1]int
	maxMS                              int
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
	Time   time.Time `json:"time"`
	Active int       `json:"active"`
}

type pressureSnapshot struct {
	Scope       string          `json:"scope"`
	SampledAt   time.Time       `json:"sampled_at"`
	Active      pressureActive  `json:"active"`
	Peak        int             `json:"peak"`
	Requests    int             `json:"requests"`
	P95MS       *int            `json:"p95_ms,omitempty"`
	TimeoutRate *float64        `json:"timeout_rate,omitempty"`
	Trend       []pressurePoint `json:"trend"`
}

func newAIPressure(now time.Time) *aiPressure {
	return &aiPressure{latest: now.Truncate(pressureStep), filled: 1}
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

func (s *aiPressure) end(kind int, started, now time.Time, timeout bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	b := s.advance(now)
	s.active[kind]--
	b.completed++
	if timeout {
		b.timedOut++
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
	var completed, timeouts, maxMS int
	for offset := s.filled - 1; offset >= 0; offset-- {
		b := &s.buckets[(s.index+pressureSlots-offset)%pressureSlots]
		r.Trend = append(r.Trend, pressurePoint{s.latest.Add(-time.Duration(offset) * pressureStep).UTC(), b.peak})
		r.Peak = max(r.Peak, b.peak)
		r.Requests += b.started
		completed += b.completed
		timeouts += b.timedOut
		maxMS = max(maxMS, b.maxMS)
		for i, n := range b.latency {
			histogram[i] += n
		}
	}
	if completed > 0 {
		rate := float64(timeouts) / float64(completed)
		r.TimeoutRate = &rate
	}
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

func registerAIPressureRoute(admin *gin.RouterGroup, s *aiPressure) {
	admin.GET("/overview/ai-pressure", func(c *gin.Context) {
		c.Header("Cache-Control", "no-store")
		c.JSON(http.StatusOK, s.snapshot(time.Now()))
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
		timeout := status == http.StatusGatewayTimeout || status == http.StatusRequestTimeout || errors.Is(c.Request.Context().Err(), context.DeadlineExceeded)
		s.end(kind, started, time.Now(), timeout)
	}
}
