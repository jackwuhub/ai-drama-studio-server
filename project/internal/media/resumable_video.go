package media

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strconv"
	"strings"
	"sync/atomic"
	"time"
)

// HasVideoDestination reports whether the caller owns a private staging writer.
func HasVideoDestination(ctx context.Context) bool {
	if ctx == nil {
		return false
	}
	dst, _ := ctx.Value(videoDestinationKey{}).(io.Writer)
	return dst != nil
}

// DownloadResumableVideo streams into the private destination. The opener must
// restrict the origin and send If-Range with the supplied strong ETag on resume.
// A failed call leaves the destination unpublished for its owner to discard.
func DownloadResumableVideo(ctx context.Context, open func(context.Context, int, int64, string) (*http.Response, error)) error {
	if !HasVideoDestination(ctx) || open == nil {
		return ErrDenied
	}
	dst := ctx.Value(videoDestinationKey{}).(io.Writer)
	observe, _ := ctx.Value(videoProbeObserverKey{}).(func(VideoProbeEvent))
	report := func(stage string, route int, n int64, elapsed time.Duration) {
		if observe != nil {
			observe(VideoProbeEvent{Route: route, Stage: stage, Bytes: int(n), Elapsed: elapsed})
		}
	}
	return downloadResumable(ctx, open, dst, resumablePolicy{
		maxBytes: MaxGeneratedVideoBytes, minRate: minVideoProbeBytesPerSecond,
		valid: validVideoResponse, prefix: videoPrefix,
	}, report)
}

type resumablePolicy struct {
	maxBytes   int64
	minRate    int64
	valid      func(*http.Response, int64, int64, string) bool
	prefix     func([]byte) bool
	strictRate bool
	matches    func(*http.Response, []byte) bool
}

// downloadResumable shares the probe, range and overlap checks between media
// types. The caller owns the unpublished destination and validates the result.
func downloadResumable(ctx context.Context, open func(context.Context, int, int64, string) (*http.Response, error), dst io.Writer, policy resumablePolicy, report func(string, int, int64, time.Duration)) error {
	type candidate struct {
		index   int
		resp    *http.Response
		prefix  []byte
		elapsed time.Duration
		err     error
	}
	results := make(chan candidate, videoProbeConcurrency)
	cancels := make([]context.CancelFunc, videoProbeConcurrency)
	for i := range cancels {
		work, cancel := context.WithCancel(ctx)
		cancels[i] = cancel
		go func(index int, work context.Context) {
			start := time.Now()
			r := candidate{index: index}
			r.resp, r.err = open(work, index, 0, "")
			if r.err == nil {
				if !policy.valid(r.resp, 0, 0, "") {
					r.err = ErrDenied
				} else {
					r.prefix = make([]byte, 64<<10)
					var n int
					n, r.err = io.ReadFull(r.resp.Body, r.prefix)
					r.prefix = r.prefix[:n]
					if errors.Is(r.err, io.ErrUnexpectedEOF) && (r.resp.ContentLength == int64(n) || r.resp.ContentLength < 0) {
						r.err = nil
					}
					if r.err == nil && !policy.prefix(r.prefix) {
						r.err = ErrDenied
					}
					if r.err == nil && policy.matches != nil && !policy.matches(r.resp, r.prefix) {
						r.err = ErrDenied
					}
				}
			}
			r.elapsed = time.Since(start)
			results <- r
		}(i, work)
	}
	var best *candidate
	received := 0
	probeTimedOut := false
	timer := time.NewTimer(10 * time.Second)
	defer timer.Stop()
selectLoop:
	for received < videoProbeConcurrency {
		select {
		case <-ctx.Done():
			break selectLoop
		case <-timer.C:
			probeTimedOut = true
			break selectLoop
		case r := <-results:
			received++
			if r.err != nil {
				if r.resp != nil {
					r.resp.Body.Close()
				}
				cancels[r.index]()
				continue
			}
			report("sample", r.index, int64(len(r.prefix)), r.elapsed)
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
				best.resp.Body.Close()
				cancels[best.index]()
				best = &r
			} else {
				r.resp.Body.Close()
				cancels[r.index]()
			}
		}
	}
	for i, cancel := range cancels {
		if best == nil || i != best.index {
			cancel()
		}
	}
	if pending := videoProbeConcurrency - received; pending > 0 {
		go func() {
			for range pending {
				r := <-results
				if r.resp != nil {
					r.resp.Body.Close()
				}
			}
		}()
	}
	if best == nil {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		if probeTimedOut && policy.strictRate {
			return ErrSlowImageResult
		}
		return ErrDenied
	}
	defer cancels[best.index]()
	// Exclude time spent waiting for competing probes after this stream
	// already supplied its prefix.
	startedAt := time.Now().Add(-best.elapsed)
	resp := best.resp
	defer func() {
		if resp != nil {
			resp.Body.Close()
		}
	}()
	total := resp.ContentLength
	etag := strongVideoETag(resp.Header.Get("ETag"))
	report("selected", best.index, int64(len(best.prefix)), best.elapsed)
	n, err := dst.Write(best.prefix)
	if err != nil {
		return err
	}
	if n != len(best.prefix) {
		return io.ErrShortWrite
	}
	offset := int64(n)
	tail := append([]byte(nil), best.prefix...)
	route := best.index
	cancel := cancels[route]
	defer func() { cancel() }()
	for resumes := 0; ; {
		if offset > policy.maxBytes || total > 0 && offset > total {
			return ErrDenied
		}
		if total > 0 && offset == total {
			if policy.strictRate && !transferRateOK(offset, time.Since(startedAt), policy.minRate) {
				return ErrSlowImageResult
			}
			return nil
		}
		// Only switch a slow connection when the same representation can be
		// verified. After two switches, allow a stable slow stream to finish.
		var count atomic.Int64
		var slow atomic.Bool
		stop := make(chan struct{})
		done := make(chan struct{})
		go func(body io.ReadCloser, cancel context.CancelFunc) {
			defer close(done)
			ticker := time.NewTicker(5 * time.Second)
			defer ticker.Stop()
			var previous int64
			windows := 0
			for {
				select {
				case <-stop:
					return
				case <-ticker.C:
					current := count.Load()
					if current-previous < 5*policy.minRate {
						windows++
					} else {
						windows = 0
					}
					previous = current
					if windows >= 2 && (policy.strictRate || total > 0 && resumes < 2) {
						slow.Store(true)
						cancel()
						body.Close()
						return
					}
				}
			}
		}(resp.Body, cancel)
		reader := observeDownload(ctx, resp.Body, total, offset)
		buf := make([]byte, 32<<10)
		var readErr error
		for {
			n, e := reader.Read(buf)
			if n > 0 {
				if offset+int64(n) > policy.maxBytes || total > 0 && offset+int64(n) > total {
					readErr = ErrDenied
					break
				}
				w, we := dst.Write(buf[:n])
				offset += int64(w)
				count.Add(int64(w))
				tail = videoResumeTail(tail, buf[:w])
				if we != nil || w != n {
					close(stop)
					<-done
					if we != nil {
						return we
					}
					return io.ErrShortWrite
				}
			}
			if e != nil {
				readErr = e
				break
			}
		}
		close(stop)
		<-done
		resp.Body.Close()
		cancel()
		if ctx.Err() != nil {
			return ctx.Err()
		}
		if slow.Load() && policy.strictRate && (resumes >= 2 || total <= 0 || offset == 0) {
			return ErrSlowImageResult
		}
		if errors.Is(readErr, io.EOF) && (total <= 0 || offset == total) {
			if policy.strictRate && !transferRateOK(offset, time.Since(startedAt), policy.minRate) {
				return ErrSlowImageResult
			}
			return nil
		}
		if errors.Is(readErr, ErrDenied) || total <= 0 || offset <= 0 || resumes >= 2 {
			return ErrDenied
		}
		resumes++
		if slow.Load() {
			report("slow_switch", route, offset, 0)
		} else {
			report("interrupted", route, offset, 0)
		}
		route = (route + 1) % videoProbeConcurrency
		work, nextCancel := context.WithCancel(ctx)
		cancel = nextCancel
		start := time.Now()
		// Some suppliers omit validators. Verify an overlapping window
		// against bytes already written before appending the new response.
		requestOffset := offset - int64(len(tail))
		if requestOffset <= 0 {
			cancel()
			return ErrDenied
		}
		resp, err = open(work, route, requestOffset, etag)
		if err != nil {
			cancel()
			return err
		}
		// A supplier may ignore Range. Consume the full response only when
		// its length and validator still agree, then verify the overlap.
		// Stop switching so a slow but usable connection can finish.
		if policy.valid(resp, 0, 0, "") && resp.ContentLength == total &&
			(etag == "" || strongVideoETag(resp.Header.Get("ETag")) == etag) {
			if _, err := io.CopyN(io.Discard, resp.Body, requestOffset); err != nil {
				resp.Body.Close()
				cancel()
				return ErrDenied
			}
			resumes = 2
			report("range_ignored", route, offset, time.Since(start))
		} else if !policy.valid(resp, requestOffset, total, etag) {
			resp.Body.Close()
			cancel()
			return ErrDenied
		}
		overlap := make([]byte, len(tail))
		if _, err := io.ReadFull(resp.Body, overlap); err != nil || !bytes.Equal(overlap, tail) {
			resp.Body.Close()
			cancel()
			return ErrDenied
		}
		report("resumed", route, offset, time.Since(start))
	}
}

// A result completed within one second has no sustained slow transfer to
// diagnose.
func transferRateOK(size int64, elapsed time.Duration, minRate int64) bool {
	return elapsed < time.Second || float64(size)/elapsed.Seconds() >= float64(minRate)
}

func strongVideoETag(s string) string {
	s = strings.TrimSpace(s)
	if len(s) < 2 || s[0] != '"' || s[len(s)-1] != '"' || strings.ContainsAny(s[1:len(s)-1], "\"\r\n") {
		return ""
	}
	return s
}

func validVideoResponse(resp *http.Response, offset, total int64, etag string) bool {
	if resp == nil || resp.Body == nil || resp.ContentLength > MaxGeneratedVideoBytes || resp.ContentLength == 0 || resp.Uncompressed {
		return false
	}
	encoding := strings.TrimSpace(resp.Header.Get("Content-Encoding"))
	if encoding != "" && !strings.EqualFold(encoding, "identity") {
		return false
	}
	typ := strings.TrimSpace(strings.Split(resp.Header.Get("Content-Type"), ";")[0])
	if !strings.EqualFold(typ, "video/mp4") {
		return false
	}
	if offset == 0 {
		return resp.StatusCode == http.StatusOK
	}
	if resp.StatusCode != http.StatusPartialContent || etag != "" && strongVideoETag(resp.Header.Get("ETag")) != etag || resp.ContentLength != total-offset {
		return false
	}
	return resp.Header.Get("Content-Range") == fmt.Sprintf("bytes %d-%d/%s", offset, total-1, strconv.FormatInt(total, 10))
}

// Keep a bounded overlap for servers that support Range without a strong ETag.
func videoResumeTail(tail, data []byte) []byte {
	const size = 64 << 10
	if len(data) >= size {
		return append(tail[:0], data[len(data)-size:]...)
	}
	if len(tail)+len(data) > size {
		drop := len(tail) + len(data) - size
		copy(tail, tail[drop:])
		tail = tail[:len(tail)-drop]
	}
	return append(tail, data...)
}
