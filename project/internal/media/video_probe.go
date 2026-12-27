package media

import (
	"context"
	"errors"
	"io"
	"mime"
	"net"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"golang.org/x/sync/semaphore"
)

const videoProbeBytes = 3 << 20
const videoProbeLargeSampleBytes = 512 << 10
const videoProbeConcurrency = 5
const videoProbeInitial = 2
const videoProbeWindow = 500 * time.Millisecond
const videoProbeMaxWindow = time.Second
const videoProbeMinBytes = 64 << 10
const videoTransferIdle = 20 * time.Second
const videoProbeDeadline = 12 * time.Second

// 1 MB/s is only a hint to stop opening competing reads; it never disqualifies
// a viable stream or interrupts a stream that is still delivering bytes.
const videoProbeFastBytesPerSecond = 1_000_000

var videoProbeSlots = semaphore.NewWeighted(12)

var ErrVideoTransferIdle = errors.New("video result transfer stopped receiving bytes")
var ErrVideoTransferBudget = errors.New("video result transfer exceeded its time budget")

// VideoProbeEvent contains timing only. Resource URLs and credentials are excluded.
type VideoProbeEvent struct {
	Route    int
	Stage    string
	Bytes    int
	Total    int64  // -1 if the HTTP response did not provide a reliable length.
	Protocol string // Empty if unavailable.
	Elapsed  time.Duration
}

type videoProbeObserverKey struct{}
type videoDestinationKey struct{}
type videoTransferBudgetKey struct{}

// WithVideoDestination streams the selected response into a private staging
// writer. The caller must discard that writer on any error.
func WithVideoDestination(ctx context.Context, dst io.Writer) context.Context {
	return context.WithValue(ctx, videoDestinationKey{}, dst)
}

func WithVideoProbeObserver(ctx context.Context, observe func(VideoProbeEvent)) context.Context {
	if observe == nil {
		return ctx
	}
	if previous, _ := ctx.Value(videoProbeObserverKey{}).(func(VideoProbeEvent)); previous != nil {
		next := observe
		observe = func(event VideoProbeEvent) { previous(event); next(event) }
	}
	return context.WithValue(ctx, videoProbeObserverKey{}, observe)
}

// WithVideoTransferBudget controls the winner's body transfer time, starting
// at selection. Size is -1 when unknown. The request context remains an upper
// bound, including while waiting for shared slots. Returning <= 0 leaves only
// the caller's deadline and the idle watchdog.
func WithVideoTransferBudget(ctx context.Context, budget func(totalBytes int64) time.Duration) context.Context {
	return context.WithValue(ctx, videoTransferBudgetKey{}, budget)
}

type videoSample struct {
	index    int
	body     io.ReadCloser
	prefix   []byte
	started  time.Time
	elapsed  time.Duration
	total    int64
	protocol string
	complete bool
	err      error
}

func (s videoSample) speed() float64 {
	return float64(len(s.prefix)) / max(s.elapsed.Seconds(), 0.000001)
}

// ProbeVideoStream opens two routes and adds optional routes only while the
// samples are inconclusive or slow. The opener owns URL and credential policy
// and must honor context cancellation. Only the winner reaches the destination.
func ProbeVideoStream(ctx context.Context, open func(context.Context, int) (io.ReadCloser, error)) ([]byte, error) {
	if ctx == nil || open == nil {
		return nil, ErrDenied
	}
	// Reserve both initial slots atomically: never hold one while waiting for
	// another. Optional probes never wait, so a batch cannot deadlock itself.
	if err := videoProbeSlots.Acquire(ctx, videoProbeInitial); err != nil {
		return nil, err
	}
	observe, _ := ctx.Value(videoProbeObserverKey{}).(func(VideoProbeEvent))
	var observeMu sync.Mutex
	report := func(event VideoProbeEvent) {
		if observe != nil {
			observeMu.Lock()
			defer observeMu.Unlock()
			observe(event)
		}
	}
	results := make(chan videoSample, videoProbeConcurrency)
	var cancels [videoProbeConcurrency]context.CancelFunc
	started, received := 0, 0
	launch := func() {
		index := started
		started++
		work, cancel := context.WithCancel(ctx)
		cancels[index] = cancel
		go func() {
			r := videoSample{index: index, started: time.Now(), total: -1}
			report(r.event("started", 0))
			body, err := open(work, index)
			if err != nil || body == nil {
				if body != nil {
					body.Close()
				}
				videoProbeSlots.Release(1)
				if err == nil {
					err = ErrDenied
				}
				stage := "open_error"
				if errors.Is(err, ErrResultExpired) {
					stage = "expired"
				} else if work.Err() != nil {
					stage = "canceled"
				}
				report(r.event(stage, 0))
				r.err = err
				results <- r
				return
			}
			if b, ok := body.(interface{ downloadLength() int64 }); ok && b.downloadLength() > 0 && b.downloadLength() <= MaxGeneratedVideoBytes {
				r.total = b.downloadLength()
			}
			if b, ok := body.(interface{ downloadProtocol() string }); ok {
				r.protocol = b.downloadProtocol()
			}
			r.body = &videoProbeBody{ReadCloser: body}
			report(r.event("opened", 0))
			r.prefix, r.complete, r.err = readVideoRouteSample(r.body, r.total, func(n int) { report(r.event("first_byte", n)) })
			r.elapsed = time.Since(r.started)
			stage := "sample"
			if r.err != nil || !videoPrefix(r.prefix) || r.complete && ValidateVideo(r.prefix) != nil {
				stage = "invalid_sample"
				if r.err != nil {
					stage = "read_error"
				}
				if work.Err() != nil {
					stage = "canceled"
				}
				r.body.Close()
				r.body = nil
				r.err = ErrDenied
			}
			report(r.event(stage, len(r.prefix)))
			results <- r
		}()
	}
	for range videoProbeInitial {
		launch()
	}
	expand := func() bool {
		if started == videoProbeConcurrency || !videoProbeSlots.TryAcquire(1) {
			return false
		}
		launch()
		return true
	}
	closeLoser := func(r videoSample) {
		if r.body != nil {
			cancels[r.index]()
			r.body.Close()
			report(r.event("canceled", len(r.prefix)))
		}
	}
	after := time.NewTimer(videoProbeDeadline)
	defer after.Stop()
	hint := time.NewTicker(500 * time.Millisecond)
	defer hint.Stop()
	var best *videoSample
	var selectAt time.Time
	expired := 0
loop:
	for {
		if received == started {
			if best != nil && (best.complete || best.speed() >= videoProbeFastBytesPerSecond || started == videoProbeConcurrency) {
				break
			}
			if !expand() {
				break
			}
		}
		select {
		case <-ctx.Done():
			if best != nil {
				closeLoser(*best)
				best = nil
			}
			break loop
		case <-after.C:
			break loop
		case now := <-hint.C:
			if !selectAt.IsZero() && !now.Before(selectAt) {
				break loop
			}
			// No sample yet could mean a slow handshake or response. Open an
			// extra route occasionally, not all three at once on every result.
			if best == nil || best.speed() < videoProbeFastBytesPerSecond {
				expand()
			}
		case r := <-results:
			received++
			if r.err != nil {
				if errors.Is(r.err, ErrResultExpired) {
					expired++
				}
				continue
			}
			if best == nil || r.complete || r.speed() > best.speed() {
				if best != nil {
					closeLoser(*best)
				}
				best = &r
			} else {
				closeLoser(r)
			}
			if best.complete {
				break loop
			}
			if selectAt.IsZero() && best.speed() >= videoProbeFastBytesPerSecond {
				selectAt = time.Now().Add(250 * time.Millisecond)
			}
		}
	}
	// Cancel losers and close any late responses without blocking the winner.
	for i, cancel := range cancels[:started] {
		if best == nil || i != best.index {
			cancel()
		}
	}
	remaining := started - received
	if remaining > 0 {
		go func() {
			for range remaining {
				r := <-results
				closeLoser(r)
			}
		}()
	}
	if best == nil {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		if expired == videoProbeConcurrency {
			return nil, ErrResultExpired
		}
		if remaining > 0 {
			return nil, ErrVideoTransferIdle
		}
		return nil, ErrDenied
	}
	defer cancels[best.index]()
	defer best.body.Close()
	report(best.event("selected", len(best.prefix)))
	return finishVideoTransfer(ctx, *best, report, cancels[best.index], videoTransferIdle)
}

func (r videoSample) event(stage string, n int) VideoProbeEvent {
	return VideoProbeEvent{Route: r.index, Stage: stage, Bytes: n, Total: r.total, Protocol: r.protocol, Elapsed: time.Since(r.started)}
}

type videoProbeBody struct {
	io.ReadCloser
	once sync.Once
}

func (b *videoProbeBody) Close() error {
	b.once.Do(func() { defer videoProbeSlots.Release(1); _ = b.ReadCloser.Close() })
	return nil
}

func finishVideoTransfer(ctx context.Context, best videoSample, report func(VideoProbeEvent), cancel context.CancelFunc, idle time.Duration) ([]byte, error) {
	total := best.total
	dst, _ := ctx.Value(videoDestinationKey{}).(io.Writer)
	if dst != nil {
		n, err := dst.Write(best.prefix)
		if err == nil && n != len(best.prefix) {
			err = io.ErrShortWrite
		}
		if err != nil {
			report(best.event("write_error", n))
			return nil, err
		}
	}
	if best.complete {
		observeDownload(ctx, best.body, total, int64(len(best.prefix)))
		report(best.event("transfer_complete", len(best.prefix)))
		if dst != nil {
			return nil, nil
		}
		return best.prefix, nil
	}
	// Stop for an idle read or a size-aware total budget, never because a
	// live connection fails a throughput threshold partway through its file.
	var budget = 8 * time.Minute
	if choose, _ := ctx.Value(videoTransferBudgetKey{}).(func(int64) time.Duration); choose != nil {
		budget = choose(total)
	}
	var budgetC <-chan time.Time
	if budget > 0 {
		t := time.NewTimer(budget)
		defer t.Stop()
		budgetC = t.C
	}
	var read videoIdleReader
	read.Reader = best.body
	stopMonitor := make(chan struct{})
	monitorDone := make(chan struct{})
	var watchdog error
	go func() {
		defer close(monitorDone)
		ticker := time.NewTicker(min(time.Second, idle/2))
		defer ticker.Stop()
		for {
			select {
			case <-stopMonitor:
				return
			case <-ctx.Done():
				watchdog = ctx.Err()
			case <-budgetC:
				watchdog = ErrVideoTransferBudget
			case <-ticker.C:
				if since := read.waiting.Load(); since == 0 || time.Since(time.Unix(0, since)) < idle {
					continue
				}
				watchdog = ErrVideoTransferIdle
			}
			cancel()
			best.body.Close()
			return
		}
	}()
	reader := observeDownload(ctx, io.LimitReader(&read, int64(MaxGeneratedVideoBytes-len(best.prefix))+1), total, int64(len(best.prefix)))
	var rest []byte
	var written int64
	var err error
	if dst != nil {
		tracked := &videoWriteObserver{Writer: dst}
		written, err = io.Copy(tracked, reader)
		if tracked.failed {
			report(best.event("write_error", len(best.prefix)+int(written)))
		}
	} else {
		rest, err = io.ReadAll(reader)
		written = int64(len(rest))
	}
	close(stopMonitor)
	<-monitorDone
	actual := len(best.prefix) + int(written)
	if watchdog != nil {
		stage := "canceled"
		if errors.Is(watchdog, ErrVideoTransferIdle) {
			stage = "transfer_idle"
		} else if errors.Is(watchdog, ErrVideoTransferBudget) {
			stage = "transfer_budget"
		}
		report(best.event(stage, actual))
		return nil, watchdog
	}
	if err != nil || actual > MaxGeneratedVideoBytes || total > 0 && int64(actual) != total {
		report(best.event("read_error", actual))
		return nil, ErrDenied
	}
	if dst != nil {
		report(best.event("transfer_complete", actual))
		return nil, nil // The result store validates the staged file before publication.
	}
	data := append(best.prefix, rest...)
	if ValidateVideo(data) != nil {
		report(best.event("invalid_result", actual))
		return nil, ErrDenied
	}
	report(best.event("transfer_complete", actual))
	return data, nil
}

// readVideoSample measures a short transfer window. The byte limit is a cap,
// so fast connections can finish the probe early without downloading a
// fixed-size sample on every connection.
func readVideoSample(body io.Reader) ([]byte, bool, error) {
	return readVideoRouteSample(body, -1, nil)
}

func readVideoRouteSample(body io.Reader, total int64, first func(int)) ([]byte, bool, error) {
	limit := videoProbeLargeSampleBytes
	if total > 0 && total <= videoProbeBytes {
		limit = int(total)
	}
	prefix := make([]byte, 0, videoProbeMinBytes)
	buf := make([]byte, 32<<10)
	var firstByte time.Time
	emptyReads := 0
	for len(prefix) < limit {
		n, err := body.Read(buf[:min(len(buf), limit-len(prefix))])
		if n > 0 {
			if firstByte.IsZero() {
				firstByte = time.Now()
				if first != nil {
					first(n)
				}
			}
			prefix = append(prefix, buf[:n]...)
			emptyReads = 0
		} else if err == nil {
			emptyReads++
			if emptyReads >= 100 {
				return nil, false, io.ErrNoProgress
			}
		}
		if errors.Is(err, io.EOF) {
			if total > 0 && int64(len(prefix)) != total {
				return prefix, false, io.ErrUnexpectedEOF
			}
			return prefix, true, nil
		}
		if err != nil {
			return prefix, false, err
		}
		if int64(len(prefix)) == total {
			return prefix, true, nil
		}
		if !firstByte.IsZero() {
			elapsed := time.Since(firstByte)
			if elapsed >= videoProbeMaxWindow || elapsed >= videoProbeWindow && len(prefix) >= videoProbeMinBytes {
				return prefix, false, nil
			}
		}
	}
	return prefix, false, nil
}

type videoIdleReader struct {
	io.Reader
	waiting atomic.Int64
}

func (r *videoIdleReader) Read(p []byte) (int, error) {
	r.waiting.Store(time.Now().UnixNano())
	defer r.waiting.Store(0)
	return r.Reader.Read(p)
}

type videoWriteObserver struct {
	io.Writer
	failed bool
}

func (w *videoWriteObserver) Write(p []byte) (int, error) {
	n, err := w.Writer.Write(p)
	w.failed = err != nil || n != len(p)
	return n, err
}

func videoPrefix(data []byte) bool {
	typ, body, _, ok := splitMP4Box(data, true)
	if !ok || typ != "ftyp" || len(body) < 8 || (len(body)-8)%4 != 0 {
		return false
	}
	brand := string(body[:4])
	return strings.HasPrefix(brand, "iso") || strings.HasPrefix(brand, "mp4") || brand == "avc1" || brand == "M4V " || brand == "dash"
}

type videoResponseBody struct {
	io.ReadCloser
	transport *http.Transport
	total     int64
	protocol  string
}

func (b *videoResponseBody) downloadLength() int64    { return b.total }
func (b *videoResponseBody) downloadProtocol() string { return b.protocol }

func (b *videoResponseBody) Close() error {
	err := b.ReadCloser.Close()
	b.transport.CloseIdleConnections()
	return err
}

// OpenVideoResult opens a reviewed, credentialless result. Each probe can use
// a different validated DNS address when the hostname has multiple answers.
func (d *Downloader) OpenVideoResult(ctx context.Context, model, raw string, index int) (io.ReadCloser, error) {
	if d == nil || d.registry == nil || ctx == nil || d.registry.ValidateResultURL(model, VideoGeneration, raw) != nil {
		return nil, ErrDenied
	}
	for hop := 0; hop <= maxRedirects; hop++ {
		body, location, err := d.openVideoHop(ctx, raw, index)
		if err != nil {
			return nil, err
		}
		if location == "" {
			return body, nil
		}
		if hop == maxRedirects {
			return nil, ErrDenied
		}
		raw, err = checkResultRedirect(raw, location)
		if err != nil {
			return nil, ErrDenied
		}
	}
	return nil, ErrDenied
}

func (d *Downloader) openVideoHop(ctx context.Context, raw string, index int) (io.ReadCloser, string, error) {
	u, err := url.Parse(raw)
	if err != nil || u.Hostname() == "" || (u.Scheme != "https" && u.Scheme != "http") || u.User != nil {
		return nil, "", ErrDenied
	}
	lookup := d.lookupIP
	if lookup == nil {
		lookup = net.DefaultResolver.LookupIPAddr
	}
	check := d.checkIP
	if check == nil {
		check = ValidateResolvedIP
	}
	answers, err := lookup(ctx, u.Hostname())
	if err != nil || len(answers) == 0 {
		return nil, "", ErrDenied
	}
	for _, answer := range answers {
		if check(answer.IP) != nil || answer.Zone != "" {
			return nil, "", ErrDenied
		}
	}
	port := "443"
	if u.Scheme == "http" {
		port = "80"
	}
	pinned := net.JoinHostPort(answers[index%len(answers)].IP.String(), port)
	dialer := &net.Dialer{Timeout: 5 * time.Second}
	tr := &http.Transport{Proxy: nil, DisableKeepAlives: true, DisableCompression: true, TLSClientConfig: d.tlsConfig, TLSHandshakeTimeout: 5 * time.Second, ForceAttemptHTTP2: true,
		DialContext: func(ctx context.Context, network, address string) (net.Conn, error) {
			if network != "tcp" || address != net.JoinHostPort(u.Hostname(), port) {
				return nil, ErrDenied
			}
			if d.dialIP != nil {
				return d.dialIP(ctx, pinned)
			}
			return dialer.DialContext(ctx, "tcp", pinned)
		}}
	client := &http.Client{Transport: tr, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, raw, nil)
	if err != nil {
		tr.CloseIdleConnections()
		return nil, "", ErrDenied
	}
	req.Header.Set("Accept", "video/mp4")
	resp, err := client.Do(req)
	if err != nil {
		tr.CloseIdleConnections()
		return nil, "", ErrDenied
	}
	closeResponse := func() { resp.Body.Close(); tr.CloseIdleConnections() }
	if resp.StatusCode == http.StatusGone {
		closeResponse()
		return nil, "", ErrResultExpired
	}
	if resp.StatusCode >= 300 && resp.StatusCode < 400 {
		location := resp.Header.Get("Location")
		closeResponse()
		if location == "" {
			return nil, "", ErrDenied
		}
		return nil, location, nil
	}
	typ, _, err := mime.ParseMediaType(resp.Header.Get("Content-Type"))
	encoding := strings.TrimSpace(resp.Header.Get("Content-Encoding"))
	if resp.StatusCode != http.StatusOK || resp.ContentLength > MaxGeneratedVideoBytes || err != nil || typ != "video/mp4" || encoding != "" && !strings.EqualFold(encoding, "identity") {
		closeResponse()
		return nil, "", ErrDenied
	}
	return &videoResponseBody{resp.Body, tr, responseDownloadLength(resp), videoHTTPProtocol(resp)}, "", nil
}
