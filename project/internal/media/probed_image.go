package media

import (
	"bytes"
	"context"
	"errors"
	"mime"
	"net/http"
	"strconv"
	"strings"
	"time"
)

const maxProbedImageBytes = 16 << 20
const minImageBytesPerSecond = 50_000

var ErrSlowImageResult = errors.New("image result transfer is too slow")

type imageProbeObserverKey struct{}

func WithImageProbeObserver(ctx context.Context, observe func(string, int, int64, time.Duration)) context.Context {
	return context.WithValue(ctx, imageProbeObserverKey{}, observe)
}

// DownloadProbedImage selects a fast stream and verifies any resumed bytes.
// The caller must restrict origins and credentials in open.
func DownloadProbedImage(ctx context.Context, open func(context.Context, int, int64, string) (*http.Response, error)) ([]byte, string, error) {
	if ctx == nil || open == nil {
		return nil, "", ErrDenied
	}
	var data bytes.Buffer
	checkedOpen := func(work context.Context, route int, offset int64, etag string) (*http.Response, error) {
		resp, err := open(work, route, offset, etag)
		if err != nil {
			return nil, err
		}
		if resp == nil || resp.Body == nil {
			return nil, ErrDenied
		}
		typ, _, err := mime.ParseMediaType(resp.Header.Get("Content-Type"))
		if err != nil || !imageMIME(typ) {
			resp.Body.Close()
			return nil, ErrDenied
		}
		return resp, nil
	}
	report, _ := ctx.Value(imageProbeObserverKey{}).(func(string, int, int64, time.Duration))
	if report == nil {
		report = func(string, int, int64, time.Duration) {}
	}
	err := downloadResumable(ctx, checkedOpen, &data, resumablePolicy{
		maxBytes: maxProbedImageBytes, minRate: minImageBytesPerSecond,
		valid: validImageResponse, prefix: imagePrefix, strictRate: true,
		matches: func(resp *http.Response, prefix []byte) bool {
			typ, _, err := mime.ParseMediaType(resp.Header.Get("Content-Type"))
			return err == nil && http.DetectContentType(prefix) == typ
		},
	}, report)
	if err != nil {
		return nil, "", err
	}
	declared, err := ValidateImage(data.Bytes())
	if err != nil {
		return nil, "", err
	}
	return data.Bytes(), declared, nil
}

func imageMIME(typ string) bool {
	switch typ {
	case "image/png", "image/jpeg", "image/webp", "image/gif":
		return true
	}
	return false
}

func imagePrefix(b []byte) bool {
	return imageMIME(http.DetectContentType(b))
}

func validImageResponse(resp *http.Response, offset, total int64, etag string) bool {
	if resp == nil || resp.Body == nil || resp.ContentLength == 0 || resp.ContentLength > maxProbedImageBytes || resp.Uncompressed {
		return false
	}
	encoding := strings.TrimSpace(resp.Header.Get("Content-Encoding"))
	if encoding != "" && !strings.EqualFold(encoding, "identity") {
		return false
	}
	typ, _, err := mime.ParseMediaType(resp.Header.Get("Content-Type"))
	if err != nil || !imageMIME(typ) {
		return false
	}
	if offset == 0 {
		return resp.StatusCode == http.StatusOK
	}
	if resp.StatusCode != http.StatusPartialContent || etag != "" && strongVideoETag(resp.Header.Get("ETag")) != etag || resp.ContentLength != total-offset {
		return false
	}
	return resp.Header.Get("Content-Range") == "bytes "+strconv.FormatInt(offset, 10)+"-"+strconv.FormatInt(total-1, 10)+"/"+strconv.FormatInt(total, 10)
}
