package media

import (
	"context"
	"io"
	"net/http"
	"strings"
	"sync"
)

type downloadProgressKey struct{}

type downloadProgress struct {
	mu     sync.Mutex
	report func(downloaded, total int64)
}

// WithDownloadProgress observes bytes read for one resource transfer. Use a
// separate observer per resource when downloading a batch. The observation is
// synchronous, contains no URLs, and never signals that the result is usable.
// downloaded is absolute for the current attempt, not a delta. Retrying may
// restart at zero; total is -1 if it cannot be derived from the HTTP response.
func WithDownloadProgress(ctx context.Context, report func(downloaded, total int64)) context.Context {
	return context.WithValue(ctx, downloadProgressKey{}, &downloadProgress{report: report})
}

// ObserveDownloadBody wraps a validated response reader without changing what
// it consumes. The caller still owns response closure and enforces its limit.
func ObserveDownloadBody(ctx context.Context, resp *http.Response, body io.Reader) io.Reader {
	return observeDownload(ctx, body, responseDownloadLength(resp), 0)
}

// VideoDownloadBody attaches HTTP length metadata without observing reads.
// Only the selected probe emits progress, after the other streams are discarded.
func VideoDownloadBody(resp *http.Response) io.ReadCloser {
	return &downloadLengthBody{ReadCloser: resp.Body, total: responseDownloadLength(resp), protocol: videoHTTPProtocol(resp)}
}

type downloadLengthBody struct {
	io.ReadCloser
	total    int64
	protocol string
}

func (b *downloadLengthBody) downloadLength() int64    { return b.total }
func (b *downloadLengthBody) downloadProtocol() string { return b.protocol }

func videoHTTPProtocol(resp *http.Response) string {
	switch resp.Proto {
	case "HTTP/1.0", "HTTP/1.1", "HTTP/2.0", "HTTP/3.0":
		return resp.Proto
	default:
		return ""
	}
}

func responseDownloadLength(resp *http.Response) int64 {
	// A compressed, partial or chunked representation gives no reliable
	// denominator for the original resource's bytes.
	if resp.StatusCode != http.StatusOK || resp.ContentLength <= 0 || resp.Uncompressed || len(resp.TransferEncoding) > 0 {
		return -1
	}
	if enc := strings.TrimSpace(resp.Header.Get("Content-Encoding")); enc != "" && !strings.EqualFold(enc, "identity") {
		return -1
	}
	return resp.ContentLength
}

type downloadProgressReader struct {
	io.Reader
	progress          *downloadProgress
	downloaded, total int64
}

func observeDownload(ctx context.Context, body io.Reader, total, prefix int64) io.Reader {
	if ctx == nil {
		return body
	}
	p, _ := ctx.Value(downloadProgressKey{}).(*downloadProgress)
	if p == nil || p.report == nil {
		return body
	}
	p.emit(prefix, total)
	return &downloadProgressReader{Reader: body, progress: p, downloaded: prefix, total: total}
}

func (p *downloadProgress) emit(downloaded, total int64) {
	if total > 0 && downloaded > total {
		// A custom transport can return more bytes than its advertised length.
		// Do not infer a percentage from inconsistent framing.
		total = -1
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	p.report(downloaded, total)
}

func (r *downloadProgressReader) Read(p []byte) (int, error) {
	n, err := r.Reader.Read(p)
	if n > 0 {
		r.downloaded += int64(n)
		r.progress.emit(r.downloaded, r.total)
	}
	return n, err
}
