// Package media validates reviewed per-model media contracts without making
// upstream requests. This package does not publish routes or infer adapters
// from the upstream catalog.
package media

import (
	"errors"
	"fmt"
	"net/url"
	"strings"
)

var ErrDenied = errors.New("media model or input denied")

type Endpoint string

const (
	ImageGeneration Endpoint = "image_generation"
	ImageEdit       Endpoint = "image_edit"
	VideoGeneration Endpoint = "video_generation"
)

// Field is an explicitly reviewed public parameter. Only literal enum values
// and bounded integer values are accepted; arbitrary upstream JSON is denied.
type Field struct {
	Values   []string
	Min      int64
	Max      int64
	Integer  bool
	Required bool
}

type AssetRule struct {
	Field         string
	MinCount      int
	MaxCount      int
	MaxBytes      int64
	MaxTotalBytes int64
	MIMETypes     []string
	AllowURL      bool
}

// Contract must be populated from a human-reviewed model/endpoint test, not
// distributor model discovery. Hosts are exact ASCII DNS hostnames; neither
// wildcard suffixes nor arbitrary user-provided origins are supported.
type Contract struct {
	ModelID        string
	Endpoint       Endpoint
	Reviewed       bool
	ContractPassed bool
	Fields         map[string]Field
	Assets         []AssetRule
	AssetHosts     []string
	ResultHosts    []string
}

type Asset struct {
	Field string
	MIME  string
	Size  int64  // asserted size only; caller must verify actual bytes while streaming
	URL   string // mutually exclusive with uploaded bytes
}

type Request struct {
	ModelID    string
	Endpoint   Endpoint
	Parameters map[string]any
	Assets     []Asset
}

type Registry struct{ contracts map[string]Contract }

func key(model string, endpoint Endpoint) string { return model + "\x00" + string(endpoint) }

// NewRegistry rejects unsafe definitions atomically, including unreviewed
// entries, so a partial registry cannot accidentally grant a model.
func NewRegistry(contracts []Contract) (*Registry, error) {
	r := &Registry{contracts: make(map[string]Contract, len(contracts))}
	for _, c := range contracts {
		if !validModel(c.ModelID) || !validEndpoint(c.Endpoint) || !c.Reviewed || !c.ContractPassed || len(c.Fields) == 0 ||
			!validHosts(c.AssetHosts) || !validHosts(c.ResultHosts) || len(c.ResultHosts) == 0 {
			return nil, ErrDenied
		}
		copyC := c
		copyC.Fields = make(map[string]Field, len(c.Fields))
		for name, f := range c.Fields {
			if !validName(name) || (f.Integer == (len(f.Values) != 0)) || (f.Integer && (f.Min > f.Max || f.Min < 0)) {
				return nil, ErrDenied
			}
			if !f.Integer {
				if len(f.Values) == 0 || len(f.Values) > 100 {
					return nil, ErrDenied
				}
				seen := map[string]bool{}
				for _, v := range f.Values {
					if v == "" || len(v) > 128 || seen[v] {
						return nil, ErrDenied
					}
					seen[v] = true
				}
			}
			f.Values = append([]string(nil), f.Values...)
			copyC.Fields[name] = f
		}
		copyC.Assets = make([]AssetRule, len(c.Assets))
		seenAssets := map[string]bool{}
		for i, a := range c.Assets {
			if !validName(a.Field) || seenAssets[a.Field] || a.MinCount < 0 || a.MaxCount < a.MinCount || a.MaxCount < 1 || a.MaxCount > 16 || a.MaxBytes < 1 || a.MaxTotalBytes < a.MaxBytes || a.MaxTotalBytes > 100<<20 || len(a.MIMETypes) == 0 || len(a.MIMETypes) > 16 || a.AllowURL && len(c.AssetHosts) == 0 {
				return nil, ErrDenied
			}
			seenAssets[a.Field] = true
			for _, mime := range a.MIMETypes {
				if !validMIME(mime) {
					return nil, ErrDenied
				}
			}
			copyC.Assets[i] = a
			copyC.Assets[i].MIMETypes = append([]string(nil), a.MIMETypes...)
		}
		copyC.AssetHosts = append([]string(nil), c.AssetHosts...)
		copyC.ResultHosts = append([]string(nil), c.ResultHosts...)
		k := key(c.ModelID, c.Endpoint)
		if _, exists := r.contracts[k]; exists {
			return nil, ErrDenied
		}
		r.contracts[k] = copyC
	}
	return r, nil
}

func (r *Registry) Validate(req Request) error {
	if r == nil || !validModel(req.ModelID) || !validEndpoint(req.Endpoint) {
		return ErrDenied
	}
	c, ok := r.contracts[key(req.ModelID, req.Endpoint)]
	if !ok {
		return ErrDenied
	}
	for name, value := range req.Parameters {
		f, exists := c.Fields[name]
		if !exists {
			return ErrDenied
		}
		if f.Integer {
			// Parse JSON numbers into int64 before calling this API;
			// floating-point values cannot prove integer precision.
			n, ok := value.(int64)
			if !ok || n < f.Min || n > f.Max {
				return ErrDenied
			}
		} else {
			s, ok := value.(string)
			if !ok {
				return ErrDenied
			}
			allowed := false
			for _, v := range f.Values {
				if s == v {
					allowed = true
					break
				}
			}
			if !allowed {
				return ErrDenied
			}
		}
	}
	for name, f := range c.Fields {
		if f.Required {
			if _, ok := req.Parameters[name]; !ok {
				return ErrDenied
			}
		}
	}
	if len(req.Assets) > 32 {
		return ErrDenied
	}
	counts := map[string]int{}
	totals := map[string]int64{}
	for _, asset := range req.Assets {
		var rule *AssetRule
		for i := range c.Assets {
			if asset.Field == c.Assets[i].Field {
				rule = &c.Assets[i]
				break
			}
		}
		if rule == nil || asset.Size < 1 || asset.Size > rule.MaxBytes || asset.Size > rule.MaxTotalBytes-totals[asset.Field] {
			return ErrDenied
		}
		mimeAllowed := false
		for _, mime := range rule.MIMETypes {
			if asset.MIME == mime {
				mimeAllowed = true
				break
			}
		}
		if !mimeAllowed {
			return ErrDenied
		}
		if asset.URL != "" && (!rule.AllowURL || ValidateURL(asset.URL, c.AssetHosts) != nil) {
			return ErrDenied
		}
		counts[asset.Field]++
		if counts[asset.Field] > rule.MaxCount {
			return ErrDenied
		}
		totals[asset.Field] += asset.Size
	}
	for _, rule := range c.Assets {
		if counts[rule.Field] < rule.MinCount {
			return ErrDenied
		}
	}
	return nil
}

// ValidateResultURL checks the model binding and the URL syntax required
// for downloading. Result hostnames do not require an allowlist.
func (r *Registry) ValidateResultURL(model string, endpoint Endpoint, raw string) error {
	if r == nil {
		return ErrDenied
	}
	if _, ok := r.contracts[key(model, endpoint)]; !ok {
		return ErrDenied
	}
	return ValidateResultURL(raw)
}

// ValidateResultURL checks syntax only. Downloads must also validate and pin
// resolved public addresses for every hop.
func ValidateResultURL(raw string) error {
	u, err := url.Parse(raw)
	if err != nil || (u.Scheme != "https" && u.Scheme != "http") || u.Hostname() == "" {
		return ErrDenied
	}
	return ValidateURL(raw, []string{u.Hostname()})
}

func checkResultRedirect(previous, location string) (string, error) {
	if ValidateResultURL(previous) != nil {
		return "", ErrDenied
	}
	base, _ := url.Parse(previous)
	ref, err := url.Parse(location)
	if err != nil {
		return "", ErrDenied
	}
	next := base.ResolveReference(ref).String()
	if ValidateResultURL(next) != nil {
		return "", ErrDenied
	}
	return next, nil
}

func validEndpoint(e Endpoint) bool {
	return e == ImageGeneration || e == ImageEdit || e == VideoGeneration
}
func validModel(s string) bool { return validName(s) && len(s) <= 200 }
func validName(s string) bool {
	if s == "" || len(s) > 200 {
		return false
	}
	for _, ch := range s {
		if ch <= 0x20 || ch >= 0x7f || strings.ContainsRune("/?#\\%:@", ch) {
			return false
		}
	}
	return true
}
func validMIME(s string) bool {
	parts := strings.Split(s, "/")
	if len(parts) != 2 || parts[1] == "" || len(parts[1]) > 64 {
		return false
	}
	if parts[0] != "image" && parts[0] != "video" && parts[0] != "audio" {
		return false
	}
	for _, ch := range parts[1] {
		if !(ch >= 'a' && ch <= 'z' || ch >= '0' && ch <= '9' || ch == '-' || ch == '+' || ch == '.') {
			return false
		}
	}
	return true
}

// CheckRedirect explicitly checks each hop; never rely on a default HTTP
// client's implicit redirects. No network is performed here.
func CheckRedirect(previous, location string, hosts []string) (string, error) {
	if ValidateURL(previous, hosts) != nil {
		return "", ErrDenied
	}
	base, _ := url.Parse(previous)
	ref, err := url.Parse(location)
	if err != nil || ref.IsAbs() && ref.Scheme != base.Scheme {
		return "", ErrDenied
	}
	next := base.ResolveReference(ref).String()
	if err := ValidateURL(next, hosts); err != nil {
		return "", err
	}
	return next, nil
}

func (c Contract) String() string { return fmt.Sprintf("media.Contract(%s,%s)", c.ModelID, c.Endpoint) }
