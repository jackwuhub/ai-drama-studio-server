// Package xiaoxiao provides a server-credential-only adapter for xiaoxiao.lat.
package xiaoxiao

import (
	"bytes"
	"context"
	"crypto/tls"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net"
	"net/http"
	"os"
	"regexp"
	"strings"
	"syscall"
	"time"

	"ai-drama-studio-server/internal/channelmap"
	"ai-drama-studio-server/internal/upstream"
)

const BaseURL = "https://xiaoxiao.lat"
const DefaultTokenEnv = "XIAOXIAO_API_KEY"
const maxResponse = 16 << 20
const catalogPath = "/v1/models/catalog"

var (
	ErrCredential  = errors.New("xiaoxiao credential unavailable or invalid")
	ErrTransport   = errors.New("xiaoxiao request failed")
	ErrStatus      = errors.New("xiaoxiao returned an unsuccessful status")
	ErrResponse    = errors.New("xiaoxiao response invalid or too large")
	ErrUnsupported = errors.New("xiaoxiao capability unsupported")
	ErrMediaHosts  = errors.New("xiaoxiao media hosts invalid")
)

type HTTPStatusError int

func (e HTTPStatusError) Error() string { return ErrStatus.Error() }
func (e HTTPStatusError) Unwrap() error { return ErrStatus }

type HTTPErrorResponse struct {
	Status int
	Body   []byte
}

func (e HTTPErrorResponse) Error() string { return HTTPStatusError(e.Status).Error() }
func (e HTTPErrorResponse) Unwrap() []error {
	return []error{ErrStatus, HTTPStatusError(e.Status)}
}

type Client struct {
	token      string
	http       *http.Client
	mediaHosts []string
	fetchMedia mediaFetcher
}

func (c *Client) String() string   { return "xiaoxiao.Client(redacted)" }
func (c *Client) GoString() string { return c.String() }
func NewFromEnv(name string) (*Client, error) {
	if name == "" {
		name = DefaultTokenEnv
	}
	return NewClient(os.Getenv(name))
}
func NewClient(token string, wrap ...func(http.RoundTripper) http.RoundTripper) (*Client, error) {
	return NewClientWithMediaHosts(token, nil, wrap...)
}

// NewClientWithMediaHosts permits additional exact HTTPS result hostnames from
// server configuration only. The API origin is always allowed for result media.
func NewClientWithMediaHosts(token string, hosts []string, wrap ...func(http.RoundTripper) http.RoundTripper) (*Client, error) {
	if !validToken(token) {
		return nil, ErrCredential
	}
	hosts, err := mediaHostList(hosts)
	if err != nil {
		return nil, err
	}
	client, err := newHTTPClient(wrap)
	if err != nil {
		return nil, err
	}
	return &Client{token: token, mediaHosts: hosts, fetchMedia: downloadMedia, http: client}, nil
}

func validToken(token string) bool {
	if token == "" || strings.TrimSpace(token) != token || strings.ContainsAny(token, "\r\n\x00") {
		return false
	}
	for _, r := range token {
		if r <= 0x20 || r >= 0x7f {
			return false
		}
	}
	return true
}

func newHTTPClient(wrap []func(http.RoundTripper) http.RoundTripper) (*http.Client, error) {
	tr := http.DefaultTransport.(*http.Transport).Clone()
	tr.Proxy = nil
	client := &http.Client{Transport: tr, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	if len(wrap) > 0 && wrap[0] != nil {
		client.Transport = wrap[0](client.Transport)
		if client.Transport == nil {
			return nil, ErrTransport
		}
	}
	return client, nil
}
func (c *Client) request(ctx context.Context, method, path string, payload []byte) ([]byte, string, error) {
	return c.requestWithContentType(ctx, method, path, "application/json", payload)
}

func (c *Client) requestWithContentType(ctx context.Context, method, path, contentType string, payload []byte) ([]byte, string, error) {
	if c == nil || c.http == nil || c.token == "" {
		return nil, "", ErrCredential
	}
	if ctx == nil {
		return nil, "", ErrTransport
	}
	originalPath := path
	mapping, mapped := channelmap.From(ctx)
	if mapped {
		path = mapping.Route(path)
		if payload != nil && len(mapping.Request) > 0 {
			if contentType != "application/json" {
				return nil, "", ErrUnsupported
			}
			var err error
			payload, err = mapping.RequestBody(payload)
			if err != nil {
				return nil, "", ErrResponse
			}
		}
	}
	var r io.Reader
	if payload != nil {
		r = bytes.NewReader(payload)
	}
	req, e := http.NewRequestWithContext(ctx, method, BaseURL+path, r)
	if e != nil {
		return nil, "", ErrTransport
	}
	if originalPath != catalogPath {
		req.Header.Set("Authorization", "Bearer "+c.token)
	}
	if payload != nil {
		req.Header.Set("Content-Type", contentType)
	}
	if originalPath == "/v1/chat/completions" && method == http.MethodPost {
		req.Header.Set("Accept", "application/json, text/event-stream")
	} else {
		req.Header.Set("Accept", "application/json")
	}
	if method == http.MethodPost {
		req.GetBody = nil
	}
	client := *c.http
	switch {
	case originalPath == "/v1/chat/completions": // Existing non-streaming protocol owns the caller's deadline.
	case originalPath == imageGenerationPath || originalPath == imageEditPath:
		// Synchronous images may take a long time before sending any bytes.
		client.Timeout = 0
	default:
		client.Timeout = 15 * time.Second
	}
	resp, e := client.Do(req)
	if e != nil {
		if path == imageGenerationPath || path == imageEditPath {
			slog.WarnContext(ctx, "xiaoxiao image transport failed", "stage", imageTransportStage(e))
		}
		if ctx.Err() != nil {
			return nil, "", ctx.Err()
		}
		return nil, "", ErrTransport
	}
	defer resp.Body.Close()
	var requestID string
	if method == http.MethodPost {
		requestID = capturePanelRequestID(ctx, resp.Header)
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		if method == http.MethodPost && resp.StatusCode >= 400 {
			body, readErr := io.ReadAll(io.LimitReader(resp.Body, 64<<10))
			if readErr != nil || !validObject(body) {
				return nil, requestID, HTTPStatusError(resp.StatusCode)
			}
			return body, requestID, HTTPErrorResponse{Status: resp.StatusCode, Body: body}
		}
		return nil, requestID, HTTPStatusError(resp.StatusCode)
	}
	if resp.ContentLength > maxResponse {
		if path == imageGenerationPath || path == imageEditPath {
			slog.WarnContext(ctx, "xiaoxiao image response rejected", "stage", "body_limit")
		}
		return nil, requestID, ErrResponse
	}
	b, e := io.ReadAll(io.LimitReader(resp.Body, maxResponse+1))
	if e != nil || len(b) > maxResponse || !validObject(b) {
		if path == imageGenerationPath || path == imageEditPath {
			stage := "body_json"
			switch {
			case e != nil:
				stage = "body_read"
			case len(b) > maxResponse:
				stage = "body_limit"
			}
			slog.WarnContext(ctx, "xiaoxiao image response rejected", "stage", stage)
		}
		if ctx.Err() != nil {
			return nil, requestID, ctx.Err()
		}
		return nil, requestID, ErrResponse
	}
	if mapped && (method == http.MethodPost || strings.HasPrefix(originalPath, "/v1/videos/")) {
		var err error
		b, err = mapping.ResponseBody(b, method == http.MethodGet)
		if err != nil {
			return nil, requestID, ErrResponse
		}
	}
	return b, requestID, nil
}

// Keep transport diagnostics useful without logging URLs or credentials.
func imageTransportStage(err error) string {
	var dns *net.DNSError
	var cert *tls.CertificateVerificationError
	var network net.Error
	switch {
	case errors.Is(err, context.Canceled):
		return "canceled"
	case errors.As(err, &dns):
		return "dns"
	case errors.As(err, &cert):
		return "tls_certificate"
	case errors.As(err, &network) && network.Timeout():
		return "timeout"
	case errors.Is(err, syscall.ECONNRESET):
		return "connection_reset"
	case errors.Is(err, io.EOF), errors.Is(err, io.ErrUnexpectedEOF):
		return "connection_closed"
	default:
		return "connection"
	}
}

// FetchCatalog returns the provider's public model catalog unchanged.
func (c *Client) FetchCatalog(ctx context.Context) ([]byte, error) {
	b, _, e := c.request(ctx, http.MethodGet, catalogPath, nil)
	if e != nil {
		return nil, e
	}
	if _, err := ParseCatalog(b); err != nil {
		return nil, err
	}
	return b, nil
}

// FetchModelIDs checks credential visibility via the OpenAI-compatible endpoint.
func (c *Client) FetchModelIDs(ctx context.Context) ([]string, error) {
	b, _, e := c.request(ctx, http.MethodGet, "/v1/models", nil)
	if e != nil {
		return nil, e
	}
	var x struct {
		Data []struct {
			ID string `json:"id"`
		} `json:"data"`
	}
	if json.Unmarshal(b, &x) != nil || x.Data == nil || len(x.Data) > 10000 {
		return nil, ErrResponse
	}
	out := make([]string, 0, len(x.Data))
	seen := map[string]bool{}
	for _, v := range x.Data {
		if !validModelID(v.ID) || seen[v.ID] {
			return nil, ErrResponse
		}
		seen[v.ID] = true
		out = append(out, v.ID)
	}
	return out, nil
}

// Catalog contains public discovery metadata, not transport or billing policy.
type Catalog struct {
	Currency string         `json:"currency"`
	BaseURL  string         `json:"base_url"`
	Count    int            `json:"count"`
	Data     []CatalogModel `json:"data"`
}
type CatalogModel struct {
	ID          string          `json:"id"`
	Category    string          `json:"category"`
	Endpoint    string          `json:"endpoint"`
	Currency    string          `json:"currency"`
	PricingCNY  json.RawMessage `json:"pricing_cny"`
	BillingMode string          `json:"billing_mode"`
	Description string          `json:"description"`
	Parameters  json.RawMessage `json:"parameters,omitempty"`
}

// ParseCatalog validates and extracts public discovery metadata for model import.
func ParseCatalog(raw []byte) (Catalog, error) {
	var c Catalog
	if len(raw) == 0 || len(raw) > maxResponse || json.Unmarshal(raw, &c) != nil || c.Data == nil || len(c.Data) > 10000 {
		return Catalog{}, ErrResponse
	}
	if c.Count != 0 && c.Count != len(c.Data) {
		return Catalog{}, ErrResponse
	}
	seen := map[string]bool{}
	for _, m := range c.Data {
		if !validModelID(m.ID) || m.Endpoint == "" || seen[m.ID] {
			return Catalog{}, ErrResponse
		}
		seen[m.ID] = true
	}
	return c, nil
}

func validObject(p []byte) bool { return len(p) > 0 && json.Valid(p) && bytes.TrimSpace(p)[0] == '{' }

func validModelID(id string) bool {
	if id == "" || len(id) > 200 || strings.TrimSpace(id) != id {
		return false
	}
	for _, r := range id {
		if r < 0x20 || r == 0x7f {
			return false
		}
	}
	return true
}

var safeID = regexp.MustCompile(`^[a-zA-Z0-9_-]{1,128}$`)

type statementIdentityKey struct{}

// WithStatementIdentity limits statement billing to dedicated headers or the
// evidenced Xiaoxiao gateway request-ID format. Other traces and body IDs are not bills.
func WithStatementIdentity(ctx context.Context) context.Context {
	return context.WithValue(ctx, statementIdentityKey{}, true)
}

func requiresStatementIdentity(ctx context.Context) bool {
	return ctx != nil && ctx.Value(statementIdentityKey{}) == true
}

// Xiaoxiao can put both an edge trace and the panel request number in
// X-Request-Id. Across Chat, images and video submissions the panel number
// was observed as UTC yyyymmddhhmmss + nine decimal digits + 16 alphanumerics.
// This only selects a lookup candidate; settlement still requires exact wallet evidence.
var panelGatewayRequestID = regexp.MustCompile(`^[0-9]{23}[A-Za-z0-9]{16}$`)

func panelIDFromGenericHeader(headers http.Header) string {
	var exact string
	for _, line := range headers.Values("X-Request-Id") {
		for _, part := range strings.Split(line, ",") {
			id := strings.TrimSpace(part)
			if !panelGatewayRequestID.MatchString(id) {
				continue
			}
			if _, err := time.Parse("20060102150405", id[:14]); err != nil {
				continue
			}
			if exact != "" && exact != id {
				return ""
			}
			exact = id
		}
	}
	return exact
}

// Prefer the dedicated headers and never substitute a generic value when
// dedicated values disagree or are malformed.
func capturePanelRequestID(ctx context.Context, headers http.Header) string {
	var exact string
	for _, name := range []string{upstream.LedgerRequestIDHeader, "X-New-Api-Request-Id"} {
		values := headers.Values(name)
		if len(values) == 0 {
			continue
		}
		if len(values) != 1 || !safeID.MatchString(values[0]) || exact != "" && exact != values[0] {
			return ""
		}
		exact = values[0]
	}
	if exact != "" {
		return upstream.CaptureLedgerRequestID(ctx, []string{exact})
	}
	if requiresStatementIdentity(ctx) {
		if exact := panelIDFromGenericHeader(headers); exact != "" {
			return upstream.CaptureLedgerRequestID(ctx, []string{exact})
		}
		return ""
	}
	return upstream.CaptureLedgerRequestID(ctx, headers.Values("X-Request-Id"))
}

func responseID(ctx context.Context, header, body string) string {
	if header == "" && body != "" && !requiresStatementIdentity(ctx) {
		return upstream.CaptureLedgerRequestID(ctx, []string{body})
	}
	return header
}
