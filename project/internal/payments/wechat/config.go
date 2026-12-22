// Package wechat adapts WeChat Pay API v3 for direct domestic Native merchants.
package wechat

import (
	"bytes"
	"crypto/aes"
	"crypto/cipher"
	"crypto/rsa"
	"crypto/x509"
	"encoding/pem"
	"errors"
	"net"
	"net/http"
	"net/url"
	"regexp"
	"slices"
	"strings"
	"time"
)

const defaultBaseURL = "https://api.mch.weixin.qq.com"

var (
	merchantIDPattern = regexp.MustCompile(`^[0-9]{1,32}$`)
	appIDPattern      = regexp.MustCompile(`^[A-Za-z0-9]{1,32}$`)
	certIDPattern     = regexp.MustCompile(`^[A-Fa-f0-9]{1,64}$`)
	publicIDPattern   = regexp.MustCompile(`^PUB_KEY_ID_[0-9]{1,64}$`)
)

// Config supplies trusted credentials. PEM and APIv3Key values are secret-bearing
// configuration and must not be logged. Obtain platform trust material out of
// band; reload configuration to rotate it, retaining overlapping verification keys.
type Config struct {
	AppID                 string
	MerchantID            string
	MerchantSerial        string
	MerchantPrivateKeyPEM string
	APIv3Key              string
	PayNotifyURL          string
	RefundNotifyURL       string
	PlatformKeys          map[string]string // certificate serial or public key ID -> PEM
	PlatformSerial        string            // optional key to advertise during overlap
	HTTPClient            *http.Client      // optional transport override (trusted caller only)
	BaseURL               string            // test-only HTTPS loopback URL; leave empty in production
}

type platformKey struct {
	public    *rsa.PublicKey
	notAfter  time.Time
	notBefore time.Time
}

// Client is safe for concurrent use. It does not attempt automatic retries.
type Client struct {
	appID, merchantID, merchantSerial, baseURL, platformSerial string
	payNotifyURL, refundNotifyURL                              string
	merchantKey                                                *rsa.PrivateKey
	platformKeys                                               map[string]platformKey
	aead                                                       cipher.AEAD
	http                                                       *http.Client
	now                                                        func() time.Time
}

// New validates and loads the configuration without making any network calls.
func New(cfg Config) (*Client, error) {
	if !appIDPattern.MatchString(cfg.AppID) || !merchantIDPattern.MatchString(cfg.MerchantID) || !certIDPattern.MatchString(cfg.MerchantSerial) {
		return nil, errors.New("wechat pay: invalid app ID, merchant ID or merchant certificate serial")
	}
	if len(cfg.PayNotifyURL) > 255 || !validNotifyURL(cfg.PayNotifyURL) ||
		(cfg.RefundNotifyURL != "" && (len(cfg.RefundNotifyURL) > 256 || !validNotifyURL(cfg.RefundNotifyURL))) {
		return nil, errors.New("wechat pay: invalid notification URL (HTTPS with no query required)")
	}
	baseURL := defaultBaseURL
	if cfg.BaseURL != "" && cfg.BaseURL != defaultBaseURL {
		u, err := url.Parse(cfg.BaseURL)
		if err != nil || !validHTTPSURL(u) || (u.EscapedPath() != "" && u.EscapedPath() != "/") || !net.ParseIP(u.Hostname()).IsLoopback() {
			return nil, errors.New("wechat pay: API URL override must be an HTTPS loopback address")
		}
		baseURL = strings.TrimSuffix(u.String(), "/")
	}
	merchantKey, err := parseMerchantKey(cfg.MerchantPrivateKeyPEM)
	if err != nil {
		return nil, err
	}
	if len(cfg.APIv3Key) != 32 {
		return nil, errors.New("wechat pay: APIv3 key must contain exactly 32 bytes")
	}
	block, err := aes.NewCipher([]byte(cfg.APIv3Key))
	if err != nil {
		return nil, errors.New("wechat pay: invalid APIv3 key")
	}
	aead, err := cipher.NewGCM(block)
	if err != nil {
		return nil, errors.New("wechat pay: could not initialize notification cipher")
	}
	if len(cfg.PlatformKeys) == 0 {
		return nil, errors.New("wechat pay: at least one trusted platform key is required")
	}
	platformKeys := make(map[string]platformKey, len(cfg.PlatformKeys))
	var publicIDs []string
	for id, contents := range cfg.PlatformKeys {
		key, err := parsePlatformKey(id, contents)
		if err != nil {
			return nil, err
		}
		if key.public.Equal(&merchantKey.PublicKey) {
			return nil, errors.New("wechat pay: merchant key must not be used for platform verification")
		}
		if publicIDPattern.MatchString(id) {
			publicIDs = append(publicIDs, id)
		}
		id = normalizeSerial(id)
		if _, exists := platformKeys[id]; exists {
			return nil, errors.New("wechat pay: duplicate platform certificate serial")
		}
		platformKeys[id] = key
	}
	platformSerial := normalizeSerial(cfg.PlatformSerial)
	switch {
	case platformSerial != "":
		if _, ok := platformKeys[platformSerial]; !ok {
			return nil, errors.New("wechat pay: preferred platform key is not trusted")
		}
	case len(publicIDs) == 1:
		platformSerial = publicIDs[0]
	case len(publicIDs) > 1:
		return nil, errors.New("wechat pay: select a preferred platform public key during rotation")
	case len(platformKeys) == 1:
		for id := range platformKeys {
			platformSerial = id
		}
	}

	httpClient := http.Client{Timeout: 10 * time.Second}
	if cfg.HTTPClient != nil {
		httpClient = *cfg.HTTPClient
		if httpClient.Timeout <= 0 {
			httpClient.Timeout = 10 * time.Second
		}
	}
	httpClient.Jar = nil
	httpClient.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	return &Client{
		appID: cfg.AppID, merchantID: cfg.MerchantID, merchantSerial: normalizeSerial(cfg.MerchantSerial),
		baseURL: baseURL, platformSerial: platformSerial, platformKeys: platformKeys,
		payNotifyURL: cfg.PayNotifyURL, refundNotifyURL: cfg.RefundNotifyURL,
		merchantKey: merchantKey, aead: aead, http: &httpClient, now: time.Now,
	}, nil
}

func validNotifyURL(value string) bool {
	u, err := url.Parse(value)
	return err == nil && validHTTPSURL(u)
}

func validHTTPSURL(u *url.URL) bool {
	return u.Scheme == "https" && u.Hostname() != "" && u.User == nil && u.Opaque == "" &&
		u.RawQuery == "" && !u.ForceQuery && u.Fragment == ""
}

func normalizeSerial(id string) string {
	if certIDPattern.MatchString(id) {
		return strings.ToUpper(id)
	}
	return id
}

func singlePEM(value string) *pem.Block {
	trimmed := bytes.TrimSpace([]byte(value))
	if !bytes.HasPrefix(trimmed, []byte("-----BEGIN ")) {
		return nil
	}
	block, rest := pem.Decode(trimmed)
	if len(bytes.TrimSpace(rest)) != 0 || block == nil || len(block.Headers) != 0 {
		return nil
	}
	return block
}

func parseMerchantKey(value string) (*rsa.PrivateKey, error) {
	invalid := errors.New("wechat pay: invalid merchant RSA-2048 private key PEM")
	block := singlePEM(value)
	if block == nil {
		return nil, invalid
	}
	var key *rsa.PrivateKey
	var err error
	switch block.Type {
	case "RSA PRIVATE KEY":
		key, err = x509.ParsePKCS1PrivateKey(block.Bytes)
	case "PRIVATE KEY":
		var parsed any
		parsed, err = x509.ParsePKCS8PrivateKey(block.Bytes)
		key, _ = parsed.(*rsa.PrivateKey)
	}
	if err != nil || key == nil || key.N.BitLen() != 2048 || key.Validate() != nil || len(key.Primes) != 2 {
		return nil, invalid
	}
	key.Precompute()
	return key, nil
}

func parsePlatformKey(id, value string) (platformKey, error) {
	invalid := errors.New("wechat pay: invalid platform RSA-2048 verification key, certificate or serial")
	block := singlePEM(value)
	if block == nil {
		return platformKey{}, invalid
	}
	var result platformKey
	switch block.Type {
	case "PUBLIC KEY", "RSA PUBLIC KEY":
		if !publicIDPattern.MatchString(id) {
			return platformKey{}, invalid
		}
		if block.Type == "RSA PUBLIC KEY" {
			result.public, _ = x509.ParsePKCS1PublicKey(block.Bytes)
		} else {
			parsed, _ := x509.ParsePKIXPublicKey(block.Bytes)
			result.public, _ = parsed.(*rsa.PublicKey)
		}
	case "CERTIFICATE":
		cert, err := x509.ParseCertificate(block.Bytes)
		if err != nil || !certIDPattern.MatchString(id) || !strings.EqualFold(cert.SerialNumber.Text(16), id) ||
			(cert.KeyUsage != 0 && cert.KeyUsage&x509.KeyUsageDigitalSignature == 0) {
			return platformKey{}, invalid
		}
		result.public, _ = cert.PublicKey.(*rsa.PublicKey)
		result.notBefore, result.notAfter = cert.NotBefore, cert.NotAfter
	}
	if result.public == nil || result.public.N.BitLen() != 2048 || !slices.Contains([]int{3, 65537}, result.public.E) {
		return platformKey{}, invalid
	}
	return result, nil
}
