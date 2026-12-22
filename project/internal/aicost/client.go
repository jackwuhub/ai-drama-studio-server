// Package aicost provides a server-side client for model discovery and media requests.
// Keep upstream results and credentials out of ordinary user-facing responses and logs.
package aicost

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"os"
	"strconv"
	"strings"
	"time"
)

const (
	DefaultTokenEnv  = "AICOST_API_KEY"
	maxResponseBytes = 2 << 20
	requestTimeout   = 10 * time.Second
	trustedOrigin    = "https://www.aicost.me"
	distributorPath  = "/api/distributor/models"
)

var (
	ErrCredential = errors.New("aicost credential unavailable or invalid")
	ErrTransport  = errors.New("aicost request failed")
	ErrStatus     = errors.New("aicost returned an unsuccessful status")
	ErrResponse   = errors.New("aicost response invalid or too large")
)

// HTTPStatusError carries only the numeric status, never headers or bodies.
type HTTPStatusError int

func (e HTTPStatusError) Error() string { return ErrStatus.Error() + ": HTTP " + strconv.Itoa(int(e)) }
func (e HTTPStatusError) Unwrap() error { return ErrStatus }

// Client keeps its bearer credential private and uses fixed upstream paths.
type Client struct {
	endpoint string
	token    string
	http     *http.Client
}

// String and GoString prevent accidental diagnostic formatting from exposing
// private fields (including the bearer token).
func (c *Client) String() string   { return "aicost.Client(redacted)" }
func (c *Client) GoString() string { return c.String() }

// NewFromEnv reads the token from a server-side environment variable. The
// origin is intentionally not configurable by environment or caller input.
// Pass an empty name to use AICOST_API_KEY.
func NewFromEnv(name string) (*Client, error) {
	if name == "" {
		name = DefaultTokenEnv
	}
	return NewClient(os.Getenv(name))
}

// NewClient uses a server-configured token with the fixed production origin.
func NewClient(token string, wrap ...func(http.RoundTripper) http.RoundTripper) (*Client, error) {
	c, err := newClient(trustedOrigin, token)
	if err == nil && len(wrap) > 0 {
		c.http.Transport = wrap[0](c.http.Transport)
	}
	return c, err
}

// newClient accepts another origin only for same-package httptest tests. Never
// surface a configurable origin in a production configuration or route.
func newClient(origin, token string) (*Client, error) {
	if token == "" || strings.TrimSpace(token) != token || strings.ContainsAny(token, "\r\n\x00") {
		return nil, ErrCredential
	}
	for _, r := range token {
		if r <= 0x20 || r == 0x7f {
			return nil, ErrCredential
		}
	}
	transport := http.DefaultTransport.(*http.Transport).Clone()
	transport.Proxy = nil // do not forward the credential to environment-configured proxies
	return &Client{endpoint: origin, token: token, http: &http.Client{
		Timeout: requestTimeout, Transport: transport,
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
	}}, nil
}

// FetchCatalog obtains the raw distributor catalog for operator-only import.
// It deliberately does not interpret pricing, publish models or assume that a
// catalog entry is callable. The caller must validate its schema and scope.
func (c *Client) FetchCatalog(ctx context.Context) ([]byte, error) {
	if c == nil || c.token == "" || c.token == "sk-" {
		return nil, ErrCredential
	}
	// The distributor API expects the full sk- token, including for legacy
	// configuration that stores only the token payload.
	token := "sk-" + strings.TrimPrefix(c.token, "sk-")
	body, err := c.getWithToken(ctx, distributorPath, maxResponseBytes, token)
	if err != nil {
		return nil, err
	}
	var envelope struct {
		Success bool `json:"success"`
		Data    struct {
			CatalogVersion string `json:"catalog_version"`
			Models         []struct {
				ModelName string `json:"model_name"`
			} `json:"models"`
		} `json:"data"`
	}
	if err := json.Unmarshal(body, &envelope); err != nil || !envelope.Success ||
		len(envelope.Data.CatalogVersion) > 256 || len(envelope.Data.Models) == 0 || len(envelope.Data.Models) > 10000 {
		return nil, ErrResponse
	}
	seen := make(map[string]bool, len(envelope.Data.Models))
	for _, model := range envelope.Data.Models {
		if !validModelID(model.ModelName) || seen[model.ModelName] {
			return nil, ErrResponse
		}
		seen[model.ModelName] = true
	}
	return body, nil
}

// FetchModelIDs checks only which models this credential can see. A visible ID
// does not prove model capability, availability, pricing or billing behavior.
func (c *Client) FetchModelIDs(ctx context.Context) ([]string, error) {
	body, err := c.get(ctx, "/v1/models")
	if err != nil {
		return nil, err
	}
	var response struct {
		Data []struct {
			ID string `json:"id"`
		} `json:"data"`
	}
	if err := json.Unmarshal(body, &response); err != nil || response.Data == nil || len(response.Data) > 10000 {
		return nil, ErrResponse
	}
	ids := make([]string, 0, len(response.Data))
	seen := make(map[string]bool, len(response.Data))
	for _, item := range response.Data {
		if !validModelID(item.ID) || seen[item.ID] {
			return nil, ErrResponse
		}
		ids = append(ids, item.ID)
		seen[item.ID] = true
	}
	return ids, nil
}

func validModelID(s string) bool {
	if s == "" || len(s) > 200 || strings.TrimSpace(s) != s {
		return false
	}
	for _, r := range s {
		if r < 0x21 || r == 0x7f {
			return false
		}
	}
	return true
}

func (c *Client) get(ctx context.Context, path string) ([]byte, error) {
	return c.getWithLimit(ctx, path, maxResponseBytes)
}

func (c *Client) getWithLimit(ctx context.Context, path string, max int64) ([]byte, error) {
	if c == nil {
		return nil, ErrCredential
	}
	return c.getWithToken(ctx, path, max, c.token)
}

func (c *Client) getWithToken(ctx context.Context, path string, max int64, token string) ([]byte, error) {
	if c.http == nil || token == "" {
		return nil, ErrCredential
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, c.endpoint+path, nil)
	if err != nil {
		return nil, ErrTransport
	}
	req.Header.Set("Authorization", "Bearer "+token)
	req.Header.Set("Accept", "application/json")
	resp, err := c.http.Do(req)
	if err != nil {
		// Do not propagate net/http errors: they can contain URLs or headers.
		return nil, ErrTransport
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		// Response bodies can contain upstream diagnostics and secrets.
		return nil, HTTPStatusError(resp.StatusCode)
	}
	if resp.ContentLength > max {
		return nil, ErrResponse
	}
	body, err := io.ReadAll(io.LimitReader(resp.Body, max+1))
	if err != nil || len(body) == 0 || int64(len(body)) > max || !json.Valid(body) || bytes.TrimSpace(body)[0] != '{' {
		return nil, ErrResponse
	}
	return body, nil
}
