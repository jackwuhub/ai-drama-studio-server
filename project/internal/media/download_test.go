package media

import (
	"bytes"
	"context"
	"crypto/tls"
	"crypto/x509"
	"encoding/binary"
	"fmt"
	"image"
	"image/color"
	"image/gif"
	"image/jpeg"
	"image/png"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
)

func fixturePNG(t *testing.T) []byte {
	t.Helper()
	var b bytes.Buffer
	img := image.NewRGBA(image.Rect(0, 0, 1, 1))
	img.Set(0, 0, color.RGBA{R: 255, A: 255})
	if err := png.Encode(&b, img); err != nil {
		t.Fatal(err)
	}
	return b.Bytes()
}

func fixtureMP4() []byte {
	box := func(name string, payload []byte) []byte {
		b := make([]byte, 8+len(payload))
		binary.BigEndian.PutUint32(b, uint32(len(b)))
		copy(b[4:], name)
		copy(b[8:], payload)
		return b
	}
	return bytes.Join([][]byte{
		box("ftyp", []byte("isom\x00\x00\x00\x00isom")),
		box("moov", box("mvhd", []byte{0, 0, 0, 0})),
		box("mdat", []byte{1, 2, 3, 4}),
	}, nil)
}

func TestValidateVideoSourceMP4AndMOV(t *testing.T) {
	mp4 := fixtureMP4()
	mov := bytes.Clone(mp4)
	copy(mov[8:12], "qt  ")
	for _, tt := range []struct {
		name string
		data []byte
		mime string
	}{
		{"MP4", mp4, "video/mp4"},
		{"MOV", mov, "video/quicktime"},
		{"legacy MOV", mov[20:], "video/quicktime"},
		{"truncated MOV", mov[:len(mov)-1], ""},
		{"header only", mov[:20], ""},
		{"not video", []byte("https://cdn.example/video.mp4"), ""},
	} {
		t.Run(tt.name, func(t *testing.T) {
			mime, err := ValidateVideoSource(tt.data)
			if mime != tt.mime || (err == nil) != (tt.mime != "") {
				t.Fatalf("ValidateVideoSource = %q, %v; want %q", mime, err, tt.mime)
			}
		})
	}
	if err := ValidateVideo(mov); err != ErrDenied {
		t.Fatalf("ordinary MP4 checks accepted QuickTime: %v", err)
	}
}

func TestValidateImage(t *testing.T) {
	img := image.NewRGBA(image.Rect(0, 0, 1, 1))
	var jpg, gifImage bytes.Buffer
	if err := jpeg.Encode(&jpg, img, nil); err != nil {
		t.Fatal(err)
	}
	if err := gif.Encode(&gifImage, img, nil); err != nil {
		t.Fatal(err)
	}
	webp := []byte("RIFF\x12\x00\x00\x00WEBPVP8L\x05\x00\x00\x00\x2f\x00\x00\x00\x00\x00")
	for _, tc := range []struct {
		typ  string
		data []byte
	}{
		{"image/png", fixturePNG(t)}, {"image/jpeg", jpg.Bytes()}, {"image/gif", gifImage.Bytes()}, {"image/webp", webp},
	} {
		if got, err := ValidateImage(tc.data); err != nil || got != tc.typ {
			t.Errorf("valid %s rejected: %q, %v", tc.typ, got, err)
		}
		if got, err := ValidateImage(tc.data[:len(tc.data)-1]); err != ErrDenied || got != "" {
			t.Errorf("truncated %s accepted: %q, %v", tc.typ, got, err)
		}
	}
	for _, data := range [][]byte{nil, []byte("<html>"), fixtureMP4()} {
		if got, err := ValidateImage(data); err != ErrDenied || got != "" {
			t.Errorf("non-image accepted: %q, %v", got, err)
		}
	}
}

func TestVideoSeconds(t *testing.T) {
	box := func(typ string, payload []byte) []byte {
		b := make([]byte, 8+len(payload))
		binary.BigEndian.PutUint32(b, uint32(len(b)))
		copy(b[4:8], typ)
		copy(b[8:], payload)
		return b
	}
	ftyp := box("ftyp", []byte("isom\x00\x00\x00\x00isom"))
	mdat := box("mdat", []byte{1})
	version0 := make([]byte, 100)
	binary.BigEndian.PutUint32(version0[12:], 1000)
	binary.BigEndian.PutUint32(version0[16:], 4000)
	version1 := make([]byte, 112)
	version1[0] = 1
	binary.BigEndian.PutUint32(version1[20:], 1000)
	binary.BigEndian.PutUint64(version1[24:], (1<<32)*1000)
	movie := func(header []byte) []byte { return box("moov", box("mvhd", header)) }
	unknownVersion := bytes.Clone(version0)
	unknownVersion[0] = 2
	badFlags := bytes.Clone(version0)
	badFlags[3] = 1
	zeroScale := bytes.Clone(version0)
	binary.BigEndian.PutUint32(zeroScale[12:], 0)
	fraction := bytes.Clone(version0)
	binary.BigEndian.PutUint32(fraction[16:], 4500)
	unknownDuration := bytes.Clone(version1)
	binary.BigEndian.PutUint32(unknownDuration[20:], 1)
	binary.BigEndian.PutUint64(unknownDuration[24:], ^uint64(0))
	zeroDuration := bytes.Clone(version0)
	binary.BigEndian.PutUint32(zeroDuration[16:], 0)
	for _, tc := range []struct {
		name   string
		middle []byte
		want   uint64
	}{
		{"v0", movie(version0), 4},
		{"v1 64-bit", movie(version1), 1 << 32},
		{"unknown version", movie(unknownVersion), 0},
		{"invalid flags", movie(badFlags), 0},
		{"zero timescale", movie(zeroScale), 0},
		{"fractional", movie(fraction), 0},
		{"unknown duration", movie(unknownDuration), 0},
		{"zero duration", movie(zeroDuration), 0},
		{"truncated mvhd", movie(version0[:20]), 0},
		{"truncated movie child", box("moov", append(box("mvhd", version0), 0)), 0},
		{"duplicate mvhd", box("moov", append(box("mvhd", version0), box("mvhd", version0)...)), 0},
		{"duplicate moov", append(movie(version0), movie(version0)...), 0},
		{"mvhd outside moov", box("mvhd", version0), 0},
		{"fragment only", box("moof", box("mfhd", make([]byte, 8))), 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			data := bytes.Join([][]byte{ftyp, tc.middle, mdat}, nil)
			got, err := VideoSeconds(data)
			if got != tc.want || tc.want == 0 && err != ErrDenied || tc.want != 0 && err != nil {
				t.Fatalf("duration = %d, %v; want %d", got, err, tc.want)
			}
			ceiling := tc.want
			if tc.name == "fractional" {
				ceiling = 5
			}
			if got, err := VideoDurationCeiling(data); got != ceiling || (err != nil) != (ceiling == 0) {
				t.Fatalf("duration ceiling = %d, %v; want %d", got, err, ceiling)
			}
			if tc.want > 0 {
				if _, err := VideoSeconds(data[:len(data)-1]); err != ErrDenied {
					t.Fatalf("accepted truncated mdat: %v", err)
				}
			}
		})
	}
}

func testDownloader(t *testing.T, server *httptest.Server, hosts ...string) (*Downloader, *int) {
	t.Helper()
	c := approved()
	c.ResultHosts = hosts
	r, err := NewRegistry([]Contract{c})
	if err != nil {
		t.Fatal(err)
	}
	pool := x509.NewCertPool()
	pool.AddCert(server.Certificate())
	calls := new(int)
	d := NewDownloader(r)
	d.tlsConfig = &tls.Config{RootCAs: pool} // Preserve TLS hostname verification.
	d.lookupIP = func(_ context.Context, host string) ([]net.IPAddr, error) {
		*calls++
		for _, h := range hosts {
			if h == host {
				return []net.IPAddr{{IP: net.IPv4(127, 0, 0, 1)}}, nil
			}
		}
		return nil, fmt.Errorf("unexpected hostname: %s", host)
	}
	d.checkIP = func(ip net.IP) error {
		if !ip.Equal(net.IPv4(127, 0, 0, 1)) {
			return ErrDenied
		}
		return nil
	}
	d.dialIP = func(ctx context.Context, pinned string) (net.Conn, error) {
		if pinned != "127.0.0.1:443" {
			return nil, ErrDenied
		}
		return (&net.Dialer{}).DialContext(ctx, "tcp", server.Listener.Addr().String())
	}
	return d, calls
}

func testServer(t *testing.T, handler http.HandlerFunc) *httptest.Server {
	t.Helper()
	s := httptest.NewTLSServer(handler)
	// httptest default certificate has DNS SAN example.com, which is an
	// operator-reviewable exact host for tests (never a production allowlist).
	return s
}

func TestDownloadResultRequiresTrustedLookupAndValidatesEveryHop(t *testing.T) {
	fixture := fixturePNG(t)
	s := testServer(t, func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Cookie") != "" || r.URL.Host != "" {
			t.Errorf("leaked cookie or unexpected request authority")
		}
		switch r.URL.Path {
		case "/start":
			http.Redirect(w, r, "/result", http.StatusFound)
		case "/result":
			w.Header().Set("Content-Type", "image/png")
			w.Write(fixture)
		case "/evil":
			w.Header().Set("Location", "https://evil.example.org/object")
			w.WriteHeader(http.StatusFound)
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	})
	defer s.Close()
	// httptest certificate is valid for example.com, not this reviewed test
	// hostname; use only a test hostname that matches its certificate.
	d, calls := testDownloader(t, s, "example.com")
	lookup := func(context.Context) (string, error) { return "https://example.com/start", nil }
	data, typ, err := d.DownloadResult(context.Background(), "image-v1", ImageEdit, lookup)
	if err != nil || !bytes.Equal(data, fixture) || typ != "image/png" || *calls != 2 {
		t.Fatalf("result=%q type=%q calls=%d err=%v", data, typ, *calls, err)
	}
	before := *calls
	_, _, err = d.DownloadResult(context.Background(), "image-v1", ImageEdit, func(context.Context) (string, error) { return "", ErrDenied })
	if err == nil || *calls != before {
		t.Fatal("unauthorized or expired lookup made a network request")
	}
	_, _, err = d.DownloadResult(context.Background(), "image-v1", ImageEdit, func(context.Context) (string, error) { return "https://example.com/evil", nil })
	if err == nil || *calls != before+2 {
		t.Fatal("unresolvable redirect was accepted")
	}
}

func TestDownloadResultRedirectHopIsolation(t *testing.T) {
	fixture := fixturePNG(t)
	tests := []struct {
		name         string
		locations    []string
		privateHop   int32
		wantRequests int32
		wantLookups  int32
		wantDials    int32
		wantSuccess  bool
	}{
		{
			name:         "two approved redirects",
			locations:    []string{"/hop/1", "/hop/2"},
			wantRequests: 3, wantLookups: 3, wantDials: 3, wantSuccess: true,
		},
		{
			name:      "private DNS in second hop",
			locations: []string{"/hop/1"}, privateHop: 2,
			wantRequests: 1, wantLookups: 2, wantDials: 1,
		},
		{
			name:         "six redirects exceed limit",
			locations:    []string{"/hop/1", "/hop/2", "/hop/3", "/hop/4", "/hop/5", "/hop/6"},
			wantRequests: 6, wantLookups: 6, wantDials: 6,
		},
		{
			name:         "unsupported redirect scheme denied",
			locations:    []string{"ftp://example.com/hop/1"},
			wantRequests: 1, wantLookups: 1, wantDials: 1,
		},
		{
			name:         "external host DNS unavailable",
			locations:    []string{"https://outside.example.org/hop/1"},
			wantRequests: 1, wantLookups: 2, wantDials: 1,
		},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			var requests, lookups, dials atomic.Int32
			s := testServer(t, func(w http.ResponseWriter, r *http.Request) {
				requests.Add(1)
				// A redirect response's cookies must not become a request cookie;
				// neither credentials nor authorization should cross any hop.
				if r.Header.Get("Cookie") != "" || r.Header.Get("Authorization") != "" || r.URL.Host != "" {
					t.Error("request leaked credentials or used unexpected authority")
				}
				var hop int
				if _, err := fmt.Sscanf(r.URL.Path, "/hop/%d", &hop); err != nil || hop < 0 || hop > len(tc.locations) || r.URL.Path != fmt.Sprintf("/hop/%d", hop) {
					t.Error("unexpected redirect destination")
					w.WriteHeader(http.StatusNotFound)
					return
				}
				if hop < len(tc.locations) {
					w.Header().Set("Set-Cookie", "hop_secret=must-not-propagate; Secure; HttpOnly")
					w.Header().Set("Location", tc.locations[hop])
					w.WriteHeader(http.StatusFound)
					return
				}
				w.Header().Set("Content-Type", "image/png")
				_, _ = w.Write(fixture)
			})
			defer s.Close()

			d, _ := testDownloader(t, s, "example.com")
			d.lookupIP = func(_ context.Context, host string) ([]net.IPAddr, error) {
				n := lookups.Add(1)
				if host != "example.com" {
					return nil, ErrDenied
				}
				answers := []net.IPAddr{{IP: net.IPv4(127, 0, 0, 1)}}
				if n == tc.privateHop {
					// Even a secondary private DNS answer must deny before dialing.
					answers = append(answers, net.IPAddr{IP: net.IPv4(10, 0, 0, 1)})
				}
				return answers, nil
			}
			originalDial := d.dialIP
			d.dialIP = func(ctx context.Context, pinned string) (net.Conn, error) {
				dials.Add(1)
				return originalDial(ctx, pinned)
			}
			data, typ, err := d.DownloadResult(context.Background(), "image-v1", ImageEdit, func(context.Context) (string, error) {
				return "https://example.com/hop/0", nil
			})
			if (err == nil) != tc.wantSuccess {
				t.Fatalf("success=%v, want %v", err == nil, tc.wantSuccess)
			}
			if tc.wantSuccess && (!bytes.Equal(data, fixture) || typ != "image/png") {
				t.Fatal("approved redirect did not return expected media")
			}
			if requests.Load() != tc.wantRequests || lookups.Load() != tc.wantLookups || dials.Load() != tc.wantDials {
				t.Errorf("requests=%d lookups=%d dials=%d; want %d, %d, %d", requests.Load(), lookups.Load(), dials.Load(), tc.wantRequests, tc.wantLookups, tc.wantDials)
			}
		})
	}
}

func TestDownloadResultChecksRepresentationAndStructure(t *testing.T) {
	pngData := fixturePNG(t)
	var jpegData bytes.Buffer
	if err := jpeg.Encode(&jpegData, image.NewRGBA(image.Rect(0, 0, 1, 1)), nil); err != nil {
		t.Fatal(err)
	}
	var gifData bytes.Buffer
	if err := gif.Encode(&gifData, image.NewRGBA(image.Rect(0, 0, 1, 1)), nil); err != nil {
		t.Fatal(err)
	}
	validMP4Data := fixtureMP4()
	badMP4 := bytes.Clone(validMP4Data)
	binary.BigEndian.PutUint32(badMP4[28:], 0xffffffff) // Corrupt nested moov child length.
	tests := []struct {
		name, typ, encoding string
		status              int
		body                []byte
		valid               bool
	}{
		{"png", "image/png", "", 200, pngData, true},
		{"jpeg", "image/jpeg", "", 200, jpegData.Bytes(), true},
		{"gif", "image/gif", "", 200, gifData.Bytes(), true},
		{"mp4", "video/mp4", "", 200, validMP4Data, true},
		{"html masquerading", "image/png", "", 200, []byte("<script>alert(1)</script>"), false},
		{"fake png", "image/png", "", 200, []byte("\x89PNG\r\n\x1a\nnot chunks"), false},
		{"mismatched type", "image/jpeg", "", 200, pngData, false},
		{"gzip magic", "image/png", "", 200, []byte("\x1f\x8b\x08\x00fake"), false},
		{"gzip encoded", "image/png", "gzip", 200, pngData, false},
		{"br encoded", "image/png", "br", 200, pngData, false},
		{"identity", "image/png", "identity", 200, pngData, true},
		{"partial", "image/png", "", 206, pngData, false},
		{"empty", "image/png", "", 200, nil, false},
		{"bad mp4 box", "video/mp4", "", 200, badMP4, false},
		{"mp4 header only", "video/mp4", "", 200, validMP4Data[:20], false},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			s := testServer(t, func(w http.ResponseWriter, _ *http.Request) {
				w.Header().Set("Content-Type", tc.typ)
				if tc.encoding != "" {
					w.Header().Set("Content-Encoding", tc.encoding)
				}
				w.WriteHeader(tc.status)
				_, _ = w.Write(tc.body)
			})
			defer s.Close()
			d, _ := testDownloader(t, s, "example.com")
			data, typ, err := d.DownloadResult(context.Background(), "image-v1", ImageEdit, func(context.Context) (string, error) {
				return "https://example.com/result", nil
			})
			if (err == nil) != tc.valid {
				t.Fatalf("valid=%v err=%v", tc.valid, err)
			}
			if tc.valid && (!bytes.Equal(data, tc.body) || typ != tc.typ) {
				t.Fatalf("data=%x type=%q", data, typ)
			}
		})
	}
}

func TestDownloadResultDeniesPrivateDNSAndUnsafeResponses(t *testing.T) {
	s := testServer(t, func(w http.ResponseWriter, r *http.Request) {
		if strings.Contains(r.URL.Path, "large") {
			w.Header().Set("Content-Type", "image/png")
			w.Header().Set("Content-Length", "104857601")
			return
		}
		w.Header().Set("Content-Type", "text/html")
		w.Write([]byte("<html>danger</html>"))
	})
	defer s.Close()
	d, _ := testDownloader(t, s, "example.com")
	for _, path := range []string{"html", "large"} {
		_, _, err := d.DownloadResult(context.Background(), "image-v1", ImageEdit, func(context.Context) (string, error) { return "https://example.com/" + path, nil })
		if err == nil {
			t.Fatalf("accepted %s", path)
		}
	}
	d.checkIP = nil // production validator rejects loopback before any dial.
	d.dialIP = func(context.Context, string) (net.Conn, error) {
		t.Error("dialed a denied address")
		return nil, ErrDenied
	}
	_, _, err := d.DownloadResult(context.Background(), "image-v1", ImageEdit, func(context.Context) (string, error) { return "https://example.com/html", nil })
	if err == nil {
		t.Fatal("accepted private DNS")
	}
}

func TestDownloadHTTPResultWithoutCredentials(t *testing.T) {
	fixture := fixturePNG(t)
	plain := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "" || r.Header.Get("Cookie") != "" {
			t.Error("credentials leaked")
		}
		w.Header().Set("Content-Type", "image/png")
		_, _ = w.Write(fixture)
	}))
	defer plain.Close()
	tlsServer := testServer(t, func(http.ResponseWriter, *http.Request) {})
	defer tlsServer.Close()
	d, _ := testDownloader(t, tlsServer, "example.com")
	d.dialIP = func(ctx context.Context, pinned string) (net.Conn, error) {
		if pinned != "127.0.0.1:80" {
			return nil, ErrDenied
		}
		return (&net.Dialer{}).DialContext(ctx, "tcp", plain.Listener.Addr().String())
	}
	data, typ, err := d.DownloadResult(t.Context(), "image-v1", ImageEdit, func(context.Context) (string, error) { return "http://example.com/image", nil })
	if err != nil || typ != "image/png" || !bytes.Equal(data, fixture) {
		t.Fatal("HTTP result unavailable", err)
	}
}

func TestGeneratedVideoAboveInputLimit(t *testing.T) {
	base := fixtureMP4()
	video := make([]byte, (101<<20)+len(base))
	copy(video, base)
	// Append a structurally valid free box without allocating another buffer.
	binary.BigEndian.PutUint32(video[len(base):], uint32(len(video)-len(base)))
	copy(video[len(base)+4:], "free")
	if err := ValidateVideo(video); err != nil {
		t.Fatalf("generated video above input limit rejected: %v", err)
	}
	if _, err := ValidateVideoSource(video); err == nil {
		t.Fatal("input video limit unexpectedly expanded")
	}
}
