package wechat

import (
	"bytes"
	"context"
	"crypto"
	"crypto/rand"
	"crypto/rsa"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"regexp"
	"strconv"
	"time"
)

const (
	signatureType          = "WECHATPAY2-SHA256-RSA2048"
	maxResponseBytes       = 1 << 20
	signatureWindowSeconds = 300
)

var (
	// ErrSignature indicates invalid or missing WeChat Pay authentication headers.
	ErrSignature     = errors.New("wechat pay: invalid response or notification signature")
	errCodePattern   = regexp.MustCompile(`^[A-Z][A-Z0-9_]{0,63}$`)
	timestampPattern = regexp.MustCompile(`^[0-9]{1,12}$`)
	noncePattern     = regexp.MustCompile(`^[A-Za-z0-9_-]{1,128}$`)
)

// APIError reports a non-success HTTP status. Code is exposed only from a
// verified response; a status alone is not evidence of a payment's state.
type APIError struct {
	StatusCode int
	Code       string
}

func (e *APIError) IsUnsignedNotFound() bool { return e.StatusCode == http.StatusNotFound && e.Code == "" }

func (e *APIError) Error() string {
	if e.Code == "" {
		return fmt.Sprintf("wechat pay: HTTP status %d (no verified error code)", e.StatusCode)
	}
	return fmt.Sprintf("wechat pay: HTTP status %d (%s)", e.StatusCode, e.Code)
}

func (c *Client) request(ctx context.Context, method, path string, request, response any, expectedStatus int) error {
	var body []byte
	if request != nil {
		var err error
		body, err = json.Marshal(request)
		if err != nil {
			return errors.New("wechat pay: cannot encode request")
		}
	}
	req, err := http.NewRequestWithContext(ctx, method, c.baseURL+path, bytes.NewReader(body))
	if err != nil {
		return errors.New("wechat pay: cannot construct request")
	}
	if request != nil {
		// Do not replay mutation bodies during transport-level retries.
		req.GetBody = nil
	}
	if err := c.signRequest(req, body); err != nil {
		return err
	}
	req.Header.Set("Accept", "application/json")
	req.Header.Set("Content-Type", "application/json")
	if c.platformSerial != "" {
		req.Header.Set("Wechatpay-Serial", c.platformSerial)
	}
	res, err := c.http.Do(req)
	if err != nil {
		if errors.Is(err, context.DeadlineExceeded) {
			return fmt.Errorf("wechat pay: transport timeout; query the original identifier: %w", context.DeadlineExceeded)
		}
		if errors.Is(err, context.Canceled) {
			return fmt.Errorf("wechat pay: transport canceled; query the original identifier: %w", context.Canceled)
		}
		return errors.New("wechat pay: transport failure; query the original identifier")
	}
	defer res.Body.Close()
	raw, err := io.ReadAll(io.LimitReader(res.Body, maxResponseBytes+1))
	if err != nil || len(raw) > maxResponseBytes {
		return errors.New("wechat pay: cannot read response or response exceeds limit")
	}
	verifyErr := c.verifySignature(res.Header, raw)
	if res.StatusCode < 200 || res.StatusCode >= 300 {
		providerErr := &APIError{StatusCode: res.StatusCode}
		if verifyErr == nil {
			var payload struct {
				Code string `json:"code"`
			}
			if json.Unmarshal(raw, &payload) == nil && errCodePattern.MatchString(payload.Code) {
				providerErr.Code = payload.Code
			}
		}
		return providerErr
	}
	if verifyErr != nil {
		return verifyErr
	}
	if res.StatusCode != expectedStatus || (response == nil && len(raw) != 0) {
		return errors.New("wechat pay: unexpected response status or body")
	}
	if response != nil && json.Unmarshal(raw, response) != nil {
		return errors.New("wechat pay: invalid response body")
	}
	return nil
}

func (c *Client) signRequest(req *http.Request, body []byte) error {
	var random [16]byte
	if _, err := rand.Read(random[:]); err != nil {
		return errors.New("wechat pay: could not generate request nonce")
	}
	nonce := hex.EncodeToString(random[:])
	timestamp := strconv.FormatInt(c.now().Unix(), 10)
	digest := sha256.Sum256([]byte(req.Method + "\n" + req.URL.RequestURI() + "\n" + timestamp + "\n" + nonce + "\n" + string(body) + "\n"))
	sig, err := rsa.SignPKCS1v15(rand.Reader, c.merchantKey, crypto.SHA256, digest[:])
	if err != nil {
		return errors.New("wechat pay: could not sign request")
	}
	req.Header.Set("Authorization", fmt.Sprintf(`%s mchid="%s",nonce_str="%s",timestamp="%s",serial_no="%s",signature="%s"`,
		signatureType, c.merchantID, nonce, timestamp, c.merchantSerial, base64.StdEncoding.EncodeToString(sig)))
	return nil
}

func (c *Client) verifySignature(header http.Header, body []byte) error {
	timestamps, nonces := header.Values("Wechatpay-Timestamp"), header.Values("Wechatpay-Nonce")
	serials, signatures := header.Values("Wechatpay-Serial"), header.Values("Wechatpay-Signature")
	types := header.Values("Wechatpay-Signature-Type")
	if len(timestamps) != 1 || len(nonces) != 1 || len(serials) != 1 || len(signatures) != 1 ||
		len(types) > 1 || (len(types) == 1 && types[0] != signatureType) ||
		!timestampPattern.MatchString(timestamps[0]) || !noncePattern.MatchString(nonces[0]) {
		return ErrSignature
	}
	key, found := c.platformKeys[normalizeSerial(serials[0])]
	if !found || len(signatures[0]) != base64.StdEncoding.EncodedLen(key.public.Size()) {
		return ErrSignature
	}
	stamp, err := strconv.ParseInt(timestamps[0], 10, 64)
	now := c.now().Unix()
	if err != nil || stamp < now-signatureWindowSeconds || stamp > now+signatureWindowSeconds {
		return ErrSignature
	}
	signedAt := time.Unix(stamp, 0)
	if !key.notAfter.IsZero() && (signedAt.Before(key.notBefore) || signedAt.After(key.notAfter)) {
		return ErrSignature
	}
	sig, err := base64.StdEncoding.Strict().DecodeString(signatures[0])
	if err != nil {
		return ErrSignature
	}
	digest := sha256.Sum256([]byte(timestamps[0] + "\n" + nonces[0] + "\n" + string(body) + "\n"))
	if rsa.VerifyPKCS1v15(key.public, crypto.SHA256, digest[:], sig) != nil {
		return ErrSignature
	}
	return nil
}
