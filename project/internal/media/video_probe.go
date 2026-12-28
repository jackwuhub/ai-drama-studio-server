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
	"sync/atomic"
	"time"
)

const videoProbeBytes = 3 << 20
const smallVideoMaxBytes = 5 << 20
const videoProbeConcurrency = 5
const videoProbeWindow = 500 * time.Millisecond
const videoProbeMaxWindow = time.Second
const videoProbeMinBytes = 64 << 10

// A healthy sample must average at least 1 MB/s, including connection and
// response latency. A fully received small video needs no further transfer.
const minVideoProbeBytesPerSecond = 1_000_000
const minSmallVideoBytesPerSecond = 300_000

var ErrSlowVideoResult = errors.New("video result transfer is too slow")

// VideoProbeEvent contains timing only. Resource URLs and credentials are excluded.
type VideoProbeEvent struct {
	Route   int
	Stage   string
	Bytes   int
	Elapsed time.Duration
}

type videoProbeObserverKey struct{}
type videoDestinationKey struct{}

// WithVideoDestination streams the selected response into a private staging
// writer. The caller must discard that writer on any error.
func WithVideoDestination(ctx context.Context, dst io.Writer) context.Context {
	return context.WithValue(ctx, videoDestinationKey{}, dst)
}

func WithVideoProbeObserver(ctx context.Context, observe func(VideoProbeEvent)) context.Context {
	return context.WithValue(ctx, videoProbeObserverKey{}, observe)
}

// ProbeVideoStream starts independent reads, samples at most 3 MiB per
// stream, then continues the fastest valid stream. The caller supplies an
// opener which enforces the provider's URL and credential policy.
func ProbeVideoStream(ctx context.Context, open func(context.Context, int) (io.ReadCloser, error)) ([]byte, error) {
	return probeVideoStream(ctx, open, false)
}

// ProbeVideoStreamWithReplacement replaces slow probes while looking for a
// fast stream, keeping at most five connections active at a time.
func ProbeVideoStreamWithReplacement(ctx context.Context, open func(context.Context, int) (io.ReadCloser, error)) ([]byte, error) {
	return probeVideoStream(ctx, open, true)
}

func probeVideoStream(ctx context.Context, open func(context.Context, int) (io.ReadCloser, error), replaceSlow bool) ([]byte, error) {
	if ctx == nil || open == nil {
		return nil, ErrDenied
	}
	observe, _ := ctx.Value(videoProbeObserverKey{}).(func(VideoProbeEvent))
	report := func(event VideoProbeEvent) {
		if observe != nil {
			observe(event)
		}
	}
	type sample struct {
		index    int
		body     io.ReadCloser
		prefix   []byte
		elapsed  time.Duration
		complete bool
		err      error
	}
	concurrency := videoProbeConcurrency
	results := make(chan sample, concurrency)
	cancels := make([]context.CancelFunc, concurrency)
	attempts := make([]int, concurrency)
	launch := func(i int) {
		attempts[i]++
		work, cancel := context.WithCancel(ctx)
		cancels[i] = cancel
		go func(index int, work context.Context) {
			start := time.Now()
			body, err := open(work, index)
			if err != nil {
				stage := "open_error"
				if work.Err() != nil {
					stage = "canceled"
				}
				report(VideoProbeEvent{Route: index, Stage: stage, Elapsed: time.Since(start)})
				results <- sample{index: index, err: err}
				return
			}
			var prefix []byte
			var complete bool
			var readErr error
			if replaceSlow {
				// Read a small declared response in full so its total transfer
				// rate and MP4 structure can be checked.
				if sized, ok := body.(interface{ downloadLength() int64 }); ok && sized.downloadLength() > 0 && sized.downloadLength() <= smallVideoMaxBytes {
					length := sized.downloadLength()
					prefix, readErr = io.ReadAll(io.LimitReader(body, length+1))
					complete = readErr == nil && int64(len(prefix)) == length
					if !complete && readErr == nil {
						readErr = ErrDenied
					}
				} else {
					prefix, complete, readErr = readVideoSampleWindow(body, 2*time.Second, 4*time.Second)
				}
			} else {
				prefix, complete, readErr = readVideoSample(body)
			}
			if readErr != nil || !videoPrefix(prefix) || complete && ValidateVideo(prefix) != nil {
				body.Close()
				stage := "invalid_or_read_error"
				if work.Err() != nil {
					stage = "canceled"
				}
				report(VideoProbeEvent{Route: index, Stage: stage, Bytes: len(prefix), Elapsed: time.Since(start)})
				results <- sample{index: index, err: ErrDenied}
				return
			}
			report(VideoProbeEvent{Route: index, Stage: "sample", Bytes: len(prefix), Elapsed: time.Since(start)})
			results <- sample{index: index, body: body, prefix: prefix, elapsed: time.Since(start), complete: complete}
		}(i, work)
	}
	for i := 0; i < concurrency; i++ {
		launch(i)
	}
	defer func() {
		for _, cancel := range cancels {
			cancel()
		}
	}()
	// Wait briefly for other healthy samples after the first success. Slow
	// streams are canceled before they can consume the full video.
	probeTimeout := 10 * time.Second
	if replaceSlow {
		// A 5 MiB file at 300 KB/s needs about 18 seconds to finish.
		probeTimeout = 25 * time.Second
	}
	timer := time.NewTimer(probeTimeout)
	defer timer.Stop()
	var best *sample
	expired := 0
	slow := 0
	received := 0
loop:
	for received < concurrency {
		select {
		case <-ctx.Done():
			for _, cancel := range cancels {
				cancel()
			}
			drain := concurrency - received
			go func() {
				for range drain {
					r := <-results
					if r.body != nil {
						r.body.Close()
					}
				}
			}()
			if best != nil {
				best.body.Close()
			}
			return nil, ctx.Err()
		case <-timer.C:
			break loop
		case r := <-results:
			received++
			if r.err != nil {
				if errors.Is(r.err, ErrResultExpired) {
					expired++
				} else if replaceSlow && best == nil && attempts[r.index] < 3 {
					cancels[r.index]()
					report(VideoProbeEvent{Route: r.index, Stage: "replaced_error"})
					launch(r.index)
					received--
				}
				continue
			}
			minRate := float64(minVideoProbeBytesPerSecond)
			if replaceSlow && r.complete {
				minRate = minSmallVideoBytesPerSecond
			}
			if (!r.complete || replaceSlow) && float64(len(r.prefix))/max(r.elapsed.Seconds(), 0.000001) < minRate {
				slow++
				r.body.Close()
				cancels[r.index]()
				if replaceSlow && best == nil && attempts[r.index] < 3 {
					report(VideoProbeEvent{Route: r.index, Stage: "replaced_slow", Bytes: len(r.prefix), Elapsed: r.elapsed})
					launch(r.index)
					received--
				}
				continue
			}
			if best == nil {
				best = &r
				if !timer.Stop() {
					select {
					case <-timer.C:
					default:
					}
				}
				timer.Reset(350 * time.Millisecond)
			} else if float64(len(r.prefix))/max(r.elapsed.Seconds(), 0.000001) > float64(len(best.prefix))/max(best.elapsed.Seconds(), 0.000001) {
				best.body.Close()
				cancels[best.index]()
				best = &r
			} else {
				r.body.Close()
				cancels[r.index]()
			}
		}
	}
	// Cancel losers and close any late responses without blocking the winner.
	for i, cancel := range cancels {
		if best == nil || i != best.index {
			cancel()
		}
	}
	remaining := concurrency - received
	if remaining > 0 {
		go func() {
			for range remaining {
				r := <-results
				if r.body != nil {
					r.body.Close()
				}
			}
		}()
	}
	if best == nil {
		if expired == concurrency {
			return nil, ErrResultExpired
		}
		if slow > 0 || remaining > 0 {
			return nil, ErrSlowVideoResult
		}
		return nil, ErrDenied
	}
	report(VideoProbeEvent{Route: best.index, Stage: "selected", Bytes: len(best.prefix), Elapsed: best.elapsed})
	defer best.body.Close()
	transferStarted := time.Now()
	total := int64(-1)
	if body, ok := best.body.(interface{ downloadLength() int64 }); ok {
		total = body.downloadLength()
	}
	dst, _ := ctx.Value(videoDestinationKey{}).(io.Writer)
	if dst != nil {
		if _, err := dst.Write(best.prefix); err != nil {
			return nil, err
		}
	}
	if best.complete {
		observeDownload(ctx, best.body, total, int64(len(best.prefix)))
		if dst != nil {
			return nil, nil
		}
		return best.prefix, nil
	}
	// A good prefix can still be followed by a stalled transfer. Monitor
	// sustained slow windows and cancel this stream so the caller can re-probe.
	var transferred atomic.Int64
	stopMonitor := make(chan struct{})
	monitorDone := make(chan struct{})
	var stalled atomic.Bool
	go func() {
		defer close(monitorDone)
		ticker := time.NewTicker(5 * time.Second)
		defer ticker.Stop()
		var previous int64
		slowWindows := 0
		for {
			select {
			case <-stopMonitor:
				return
			case <-ticker.C:
				current := transferred.Load()
				if current-previous < 5*minVideoProbeBytesPerSecond {
					slowWindows++
				} else {
					slowWindows = 0
				}
				previous = current
				if slowWindows >= 2 {
					stalled.Store(true)
					cancels[best.index]()
					best.body.Close()
					return
				}
			}
		}
	}()
	reader := observeDownload(ctx, io.LimitReader(&countedVideoReader{Reader: best.body, count: &transferred}, int64(MaxGeneratedVideoBytes-len(best.prefix))+1), total, int64(len(best.prefix)))
	var rest []byte
	var written int64
	var err error
	if dst != nil {
		written, err = io.Copy(dst, reader)
	} else {
		rest, err = io.ReadAll(reader)
		written = int64(len(rest))
	}
	close(stopMonitor)
	<-monitorDone
	if stalled.Load() {
		return nil, ErrSlowVideoResult
	}
	if err != nil || written > int64(MaxGeneratedVideoBytes-len(best.prefix)) {
		return nil, ErrDenied
	}
	// Check the winning stream's overall rate before publishing it.
	if replaceSlow && float64(written+int64(len(best.prefix)))/max((best.elapsed+time.Since(transferStarted)).Seconds(), 0.000001) < minVideoProbeBytesPerSecond {
		return nil, ErrSlowVideoResult
	}
	if dst != nil {
		return nil, nil // The result store validates the staged file before publication.
	}
	data := append(best.prefix, rest...)
	if ValidateVideo(data) != nil {
		return nil, ErrDenied
	}
	return data, nil
}

// readVideoSample measures a short transfer window. The byte limit is a cap,
// so fast connections can finish the probe early without downloading a
// fixed-size sample on every connection.
func readVideoSample(body io.Reader) ([]byte, bool, error) {
	return readVideoSampleWindow(body, videoProbeWindow, videoProbeMaxWindow)
}

func readVideoSampleWindow(body io.Reader, window, maxWindow time.Duration) ([]byte, bool, error) {
	prefix := make([]byte, 0, videoProbeMinBytes)
	buf := make([]byte, 32<<10)
	var firstByte time.Time
	emptyReads := 0
	for len(prefix) < videoProbeBytes {
		n, err := body.Read(buf[:min(len(buf), videoProbeBytes-len(prefix))])
		if n > 0 {
			if firstByte.IsZero() {
				firstByte = time.Now()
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
			return prefix, true, nil
		}
		if err != nil {
			return nil, false, err
		}
		if !firstByte.IsZero() {
			elapsed := time.Since(firstByte)
			if elapsed >= maxWindow || elapsed >= window && len(prefix) >= videoProbeMinBytes {
				return prefix, false, nil
			}
		}
	}
	return prefix, false, nil
}

type countedVideoReader struct {
	io.Reader
	count *atomic.Int64
}

func (r *countedVideoReader) Read(p []byte) (int, error) {
	n, err := r.Reader.Read(p)
	r.count.Add(int64(n))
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
}

func (b *videoResponseBody) downloadLength() int64 { return b.total }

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
	tr := &http.Transport{Proxy: nil, DisableKeepAlives: true, DisableCompression: true, TLSClientConfig: d.tlsConfig, TLSHandshakeTimeout: 5 * time.Second,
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
	return &videoResponseBody{resp.Body, tr, responseDownloadLength(resp)}, "", nil
}
