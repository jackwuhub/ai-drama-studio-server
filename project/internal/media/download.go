package media

import (
	"bytes"
	"context"
	"crypto/tls"
	"encoding/binary"
	"errors"
	"hash/crc32"
	"io"
	"mime"
	"net"
	"net/http"
	"net/url"
	"strings"
	"time"
)

const (
	maxResultBytes = 100 << 20
	// Generated videos can exceed the input and image limits.
	MaxGeneratedVideoBytes = 256 << 20
	maxRedirects           = 5
	fetchTimeout           = 30 * time.Second
)

var ErrResultExpired = errors.New("media result expired")

// ResultLookup must retrieve the URL from a trusted task record only AFTER
// checking the requesting user's ownership and the result's validity window.
// Neither an arbitrary client URL nor a client-supplied task owner is sufficient.
// An expired or unauthorized platform retrieval window must return an error without returning a URL.
type ResultLookup func(context.Context) (string, error)

// Downloader fetches only reviewed result origins. Construct it with NewDownloader;
// the private overrides below exist exclusively for isolated package-local tests.
// It does not register an HTTP route or contact an upstream API.
type Downloader struct {
	registry  *Registry
	lookupIP  func(context.Context, string) ([]net.IPAddr, error)
	tlsConfig *tls.Config
	// Test-only hooks are deliberately unexported; production constructor never
	// permits loopback addresses or substitutes the validated dial destination.
	checkIP func(net.IP) error
	dialIP  func(context.Context, string) (net.Conn, error)
}

func NewDownloader(registry *Registry) *Downloader {
	return &Downloader{registry: registry, lookupIP: net.DefaultResolver.LookupIPAddr, checkIP: ValidateResolvedIP}
}

// FetchInputVideo retrieves a caller's public video for a platform-owned
// duration tariff. Redirects are refused and DNS answers are pinned.
func FetchInputVideo(ctx context.Context, raw string) ([]byte, error) {
	u, err := url.Parse(raw)
	if err != nil || u == nil || u.User != nil || u.Port() != "" || u.Fragment != "" ||
		u.Scheme != "https" || ValidateURL(raw, []string{u.Hostname()}) != nil {
		return nil, ErrDenied
	}
	ctx, cancel := context.WithTimeout(ctx, fetchTimeout)
	defer cancel()
	data, typ, redirect, err := (&Downloader{}).fetchHop(ctx, raw)
	if err != nil || typ != "video/mp4" || redirect != "" {
		return nil, ErrDenied
	}
	return data, nil
}

// DownloadResult returns a bounded media object. The caller must enforce task
// ownership and result expiry in lookup, before this function makes any request.
// A failure is never interpreted as permission to bypass those checks.
func (d *Downloader) DownloadResult(ctx context.Context, model string, endpoint Endpoint, lookup ResultLookup) ([]byte, string, error) {
	if d == nil || d.registry == nil || lookup == nil || ctx == nil {
		return nil, "", ErrDenied
	}
	timeout := fetchTimeout
	if endpoint == VideoGeneration {
		timeout = 3 * time.Minute
	}
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	raw, err := lookup(ctx)
	if err != nil {
		return nil, "", err
	}
	if err := d.registry.ValidateResultURL(model, endpoint, raw); err != nil {
		return nil, "", ErrDenied
	}

	for hop := 0; hop <= maxRedirects; hop++ {
		limit := int64(maxResultBytes)
		if endpoint == VideoGeneration {
			limit = MaxGeneratedVideoBytes
		}
		body, typ, location, err := d.fetchHopLimited(ctx, raw, limit)
		if err != nil {
			return nil, "", err
		}
		if location == "" {
			return body, typ, nil
		}
		if hop == maxRedirects {
			return nil, "", ErrDenied
		}
		raw, err = checkResultRedirect(raw, location)
		if err != nil {
			return nil, "", ErrDenied
		}
	}
	return nil, "", ErrDenied
}

// fetchHop builds a fresh, non-proxying, non-cookie transport for each hop.
// All DNS answers are checked, and the selected validated address is pinned in
// DialContext, so a second resolution cannot redirect a connection to an intranet.
func (d *Downloader) fetchHop(ctx context.Context, raw string) ([]byte, string, string, error) {
	return d.fetchHopLimited(ctx, raw, maxResultBytes)
}

func (d *Downloader) fetchHopLimited(ctx context.Context, raw string, limit int64) ([]byte, string, string, error) {
	u, err := url.Parse(raw)
	if err != nil || (u.Scheme != "https" && u.Scheme != "http") || u.Hostname() == "" {
		return nil, "", "", ErrDenied
	}
	lookupIP := d.lookupIP
	if lookupIP == nil {
		lookupIP = net.DefaultResolver.LookupIPAddr
	}
	checkIP := d.checkIP
	if checkIP == nil {
		checkIP = ValidateResolvedIP
	}
	answers, err := lookupIP(ctx, u.Hostname())
	if err != nil || len(answers) == 0 {
		return nil, "", "", ErrDenied
	}
	for _, answer := range answers {
		if checkIP(answer.IP) != nil || answer.Zone != "" {
			return nil, "", "", ErrDenied
		}
	}
	ip := answers[0].IP.String()
	port := "443"
	if u.Scheme == "http" {
		port = "80"
	}
	pinned := net.JoinHostPort(ip, port)
	dialer := &net.Dialer{Timeout: 5 * time.Second}
	tr := &http.Transport{
		Proxy: nil, DisableKeepAlives: true, DisableCompression: true,
		TLSClientConfig: d.tlsConfig, TLSHandshakeTimeout: 5 * time.Second,
		DialContext: func(ctx context.Context, network, address string) (net.Conn, error) {
			if address != net.JoinHostPort(u.Hostname(), port) || network != "tcp" {
				return nil, errors.New("unexpected media destination")
			}
			if d.dialIP != nil {
				return d.dialIP(ctx, pinned)
			}
			return dialer.DialContext(ctx, "tcp", pinned)
		},
	}
	defer tr.CloseIdleConnections()
	client := &http.Client{Transport: tr, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, raw, nil)
	if err != nil {
		return nil, "", "", ErrDenied
	}
	req.Header.Set("Accept", "image/png, image/jpeg, image/webp, image/gif, video/mp4")
	resp, err := client.Do(req)
	if err != nil {
		return nil, "", "", ErrDenied
	}
	defer resp.Body.Close()
	if limit == MaxGeneratedVideoBytes && resp.StatusCode == http.StatusGone {
		return nil, "", "", ErrResultExpired
	}
	if resp.StatusCode >= 300 && resp.StatusCode < 400 {
		location := resp.Header.Get("Location")
		if location == "" {
			return nil, "", "", ErrDenied
		}
		return nil, "", location, nil
	}
	if resp.StatusCode != http.StatusOK || resp.ContentLength > limit {
		return nil, "", "", ErrDenied
	}
	// Never trust a server-declared type for a transformed representation.
	// DisableCompression only prevents transparent client-side decompression;
	// servers can still send an unsolicited Content-Encoding.
	if encoding := strings.TrimSpace(resp.Header.Get("Content-Encoding")); encoding != "" && !strings.EqualFold(encoding, "identity") {
		return nil, "", "", ErrDenied
	}
	typ, _, err := mime.ParseMediaType(resp.Header.Get("Content-Type"))
	if err != nil || !allowedResultType(typ) {
		return nil, "", "", ErrDenied
	}
	if typ != "video/mp4" {
		limit = maxResultBytes
	}
	limited := ObserveDownloadBody(ctx, resp, io.LimitReader(resp.Body, limit+1))
	data, err := io.ReadAll(limited)
	if err != nil || len(data) == 0 || int64(len(data)) > limit || !validResultData(typ, data) {
		return nil, "", "", ErrDenied
	}
	return data, typ, "", nil
}

func allowedResultType(typ string) bool {
	switch typ {
	case "image/png", "image/jpeg", "image/webp", "image/gif", "video/mp4":
		return true
	}
	return false
}

// ValidateImage returns the detected MIME type of a structurally valid image.
func ValidateImage(data []byte) (string, error) {
	if len(data) > maxResultBytes {
		return "", ErrDenied
	}
	typ := http.DetectContentType(data)
	if strings.HasPrefix(typ, "image/") && validResultData(typ, data) {
		return typ, nil
	}
	return "", ErrDenied
}

func ValidateVideo(data []byte) error {
	if len(data) > MaxGeneratedVideoBytes || !validMP4(data) {
		return ErrDenied
	}
	return nil
}

// ValidateVideoSource accepts MP4 and QuickTime containers for upscale inputs
// and returns the detected MIME type. It does not decode tracks or read duration.
func ValidateVideoSource(data []byte) (string, error) {
	if len(data) > maxResultBytes {
		return "", ErrDenied
	}
	if validMP4(data) {
		return "video/mp4", nil
	}
	if header, valid := videoMovieHeader(data, true); valid && header != nil {
		return "video/quicktime", nil
	}
	return "", ErrDenied
}

// These are bounded structural checks, not media decoders. In particular,
// video boxes are traversed by their lengths, without decoding video data.
func validResultData(typ string, b []byte) bool {
	switch typ {
	case "image/png":
		return validPNG(b)
	case "image/jpeg":
		return validJPEG(b)
	case "image/webp":
		return validWebP(b)
	case "image/gif":
		return validGIF(b)
	case "video/mp4":
		return validMP4(b)
	}
	return false
}

func validPNG(b []byte) bool {
	if !bytes.HasPrefix(b, []byte("\x89PNG\r\n\x1a\n")) {
		return false
	}
	seenIDAT := false
	for off := 8; off < len(b); {
		if len(b)-off < 12 {
			return false
		}
		n := uint64(binary.BigEndian.Uint32(b[off:]))
		if n > uint64(len(b)-off-12) {
			return false
		}
		name, payload := b[off+4:off+8], b[off+8:off+8+int(n)]
		if crc32.ChecksumIEEE(b[off+4:off+8+int(n)]) != binary.BigEndian.Uint32(b[off+8+int(n):]) {
			return false
		}
		if off == 8 && (string(name) != "IHDR" || n != 13 || binary.BigEndian.Uint32(payload) == 0 || binary.BigEndian.Uint32(payload[4:]) == 0) {
			return false
		}
		off += 12 + int(n)
		switch string(name) {
		case "IDAT":
			seenIDAT = seenIDAT || n > 0
		case "IEND":
			return n == 0 && seenIDAT && off == len(b)
		}
	}
	return false
}

func validJPEG(b []byte) bool {
	if len(b) < 8 || !bytes.HasPrefix(b, []byte{0xff, 0xd8, 0xff}) || !bytes.HasSuffix(b, []byte{0xff, 0xd9}) {
		return false
	}
	// A JPEG must contain both a frame header and start-of-scan marker.
	frame, scan := false, false
	for off := 2; off < len(b)-2 && !scan; {
		if b[off] != 0xff {
			return false
		}
		for off < len(b)-2 && b[off] == 0xff {
			off++
		}
		if off >= len(b)-2 {
			return false
		}
		marker := b[off]
		off++
		if marker == 0xd8 || marker == 0xd9 || marker == 0x00 {
			return false
		}
		if marker >= 0xd0 && marker <= 0xd7 || marker == 0x01 {
			continue
		}
		if len(b)-off < 2 {
			return false
		}
		n := int(binary.BigEndian.Uint16(b[off:]))
		if n < 2 || n > len(b)-off-2 {
			return false
		}
		if marker >= 0xc0 && marker <= 0xcf && marker != 0xc4 && marker != 0xc8 && marker != 0xcc {
			frame = n >= 8 && binary.BigEndian.Uint16(b[off+3:]) != 0 && binary.BigEndian.Uint16(b[off+5:]) != 0
		}
		if marker == 0xda {
			scan = n >= 6 && off+n < len(b)-2
		}
		off += n
	}
	return frame && scan
}

func validWebP(b []byte) bool {
	if len(b) < 20 || string(b[:4]) != "RIFF" || string(b[8:12]) != "WEBP" || uint64(binary.LittleEndian.Uint32(b[4:8]))+8 != uint64(len(b)) {
		return false
	}
	first := true
	for off := 12; off < len(b); {
		if len(b)-off < 8 {
			return false
		}
		n := uint64(binary.LittleEndian.Uint32(b[off+4:]))
		if n > uint64(len(b)-off-8) || n+uint64(n&1) > uint64(len(b)-off-8) {
			return false
		}
		if first {
			chunk := b[off+8 : off+8+int(n)]
			switch string(b[off : off+4]) {
			case "VP8 ":
				if len(chunk) < 10 || !bytes.Equal(chunk[3:6], []byte{0x9d, 0x01, 0x2a}) {
					return false
				}
			case "VP8L":
				if len(chunk) < 5 || chunk[0] != 0x2f {
					return false
				}
			case "VP8X":
				if len(chunk) != 10 {
					return false
				}
			default:
				return false
			}
			first = false
		}
		off += 8 + int(n) + int(n&1)
	}
	return !first
}

func validGIF(b []byte) bool {
	if len(b) < 14 || (string(b[:6]) != "GIF87a" && string(b[:6]) != "GIF89a") || b[len(b)-1] != 0x3b || binary.LittleEndian.Uint16(b[6:8]) == 0 || binary.LittleEndian.Uint16(b[8:10]) == 0 {
		return false
	}
	off := 13
	if b[10]&0x80 != 0 {
		off += 3 * (1 << ((b[10] & 7) + 1))
	}
	if off >= len(b)-1 {
		return false
	}
	images := 0
	for off < len(b)-1 {
		switch b[off] {
		case 0x2c:
			if len(b)-off < 11 || binary.LittleEndian.Uint16(b[off+5:]) == 0 || binary.LittleEndian.Uint16(b[off+7:]) == 0 {
				return false
			}
			packed := b[off+9]
			off += 10
			if packed&0x80 != 0 {
				off += 3 * (1 << ((packed & 7) + 1))
			}
			if off >= len(b)-1 || b[off] < 2 || b[off] > 12 {
				return false
			}
			off++
			images++
		case 0x21:
			off += 2
		default:
			return false
		}
		for {
			if off >= len(b)-1 {
				return false
			}
			n := int(b[off])
			off++
			if n == 0 {
				break
			}
			if n > len(b)-1-off {
				return false
			}
			off += n
		}
	}
	return off == len(b)-1 && images > 0
}

// VideoSeconds reads the positive, whole-second duration in an MP4 movie header.
func VideoSeconds(data []byte) (uint64, error) {
	duration, scale, err := videoDurationFraction(data)
	if err != nil || duration%scale != 0 {
		return 0, ErrDenied
	}
	return duration / scale, nil
}

// VideoDurationCeiling measures the same complete MP4 that will be submitted.
// The upward rounding is for conservative reservation only, not proof of
// supplier usage or of a supplier rounding rule.
func VideoDurationCeiling(data []byte) (uint64, error) {
	duration, scale, err := videoDurationFraction(data)
	if err != nil {
		return 0, err
	}
	seconds := duration / scale
	if duration%scale != 0 {
		seconds++
	}
	return seconds, nil
}

func videoDurationFraction(data []byte) (duration, scale uint64, err error) {
	if len(data) > maxResultBytes {
		return 0, 0, ErrDenied
	}
	mvhd, valid := mp4MovieHeader(data)
	if !valid {
		return 0, 0, ErrDenied
	}
	scale, duration = movieTime(mvhd)
	if scale == 0 || duration == 0 {
		return 0, 0, ErrDenied
	}
	return duration, scale, nil
}

func movieTime(mvhd []byte) (scale, duration uint64) {
	if len(mvhd) < 4 || mvhd[1] != 0 || mvhd[2] != 0 || mvhd[3] != 0 {
		return 0, 0
	}
	switch {
	case mvhd[0] == 0 && len(mvhd) == 100:
		scale = uint64(binary.BigEndian.Uint32(mvhd[12:16]))
		duration = uint64(binary.BigEndian.Uint32(mvhd[16:20]))
		if duration == 1<<32-1 {
			return 0, 0
		}
	case mvhd[0] == 1 && len(mvhd) == 112:
		scale = uint64(binary.BigEndian.Uint32(mvhd[20:24]))
		duration = binary.BigEndian.Uint64(mvhd[24:32])
		if duration == 1<<64-1 {
			return 0, 0
		}
	default:
		return 0, 0
	}
	return scale, duration
}

func validMP4(b []byte) bool {
	_, valid := mp4MovieHeader(b)
	return valid
}

func mp4MovieHeader(b []byte) ([]byte, bool) {
	return videoMovieHeader(b, false)
}

func videoMovieHeader(b []byte, quickTime bool) ([]byte, bool) {
	typ, ftyp, rest, ok := splitMP4Box(b, true)
	if !ok {
		return nil, false
	}
	if typ == "ftyp" {
		if len(ftyp) < 8 || (len(ftyp)-8)%4 != 0 {
			return nil, false
		}
		brand := string(ftyp[:4])
		mp4Brand := strings.HasPrefix(brand, "iso") || strings.HasPrefix(brand, "mp4") || brand == "avc1" || brand == "M4V " || brand == "dash"
		if quickTime && brand != "qt  " || !quickTime && !mp4Brand {
			return nil, false
		}
	} else if quickTime && (typ == "moov" || typ == "mdat" || typ == "wide" || typ == "free" || typ == "skip") {
		rest = b // Older QuickTime files need not have an ftyp atom.
	} else {
		return nil, false
	}
	var mvhd []byte
	moovCount := 0
	movie, media := false, false
	for len(rest) != 0 {
		var payload []byte
		typ, payload, rest, ok = splitMP4Box(rest, true)
		if !ok {
			return nil, false
		}
		switch typ {
		case "moov":
			moovCount++
			mvhd, ok = movieBoxHeader(payload, "mvhd")
			if !ok {
				return nil, false
			}
			movie = true
		case "moof":
			if _, ok := movieBoxHeader(payload, "mfhd"); !ok {
				return nil, false
			}
			movie = true
		case "mdat":
			media = len(payload) > 0
		}
	}
	if moovCount != 1 {
		mvhd = nil
	}
	return mvhd, movie && media
}

func movieBoxHeader(b []byte, name string) ([]byte, bool) {
	var header []byte
	count := 0
	for len(b) != 0 {
		typ, payload, rest, ok := splitMP4Box(b, false)
		if !ok {
			return nil, false
		}
		if typ == name {
			count++
			if len(payload) >= 4 {
				header = payload
			}
		}
		b = rest
	}
	if count > 1 {
		return nil, header != nil
	}
	return header, header != nil
}

func splitMP4Box(b []byte, allowToEOF bool) (typ string, payload, rest []byte, ok bool) {
	if len(b) < 8 {
		return "", nil, nil, false
	}
	n, header := uint64(binary.BigEndian.Uint32(b)), uint64(8)
	switch {
	case n == 1:
		if len(b) < 16 {
			return "", nil, nil, false
		}
		n, header = binary.BigEndian.Uint64(b[8:]), 16
	case n == 0 && allowToEOF:
		n = uint64(len(b))
	}
	if n < header || n > uint64(len(b)) {
		return "", nil, nil, false
	}
	return string(b[4:8]), b[header:n], b[n:], true
}
