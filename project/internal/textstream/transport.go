package textstream

import (
	"errors"
	"net"
	"net/http"
	"net/http/httptrace"
	"sync/atomic"
	"time"
)

// ErrNotSent accompanies ErrTransport only when none of the attempts could
// have reached the provider. Other transport failures remain ambiguous.
var ErrNotSent = errors.New("textstream upstream request not sent")

// transportFailure exposes only fixed error codes, never the URL or raw error.
func transportFailure(err error) error {
	var gateError *requestGateError
	if errors.As(err, &gateError) {
		return errors.Join(ErrTransport, ErrNotSent, gateError)
	}
	if errors.Is(err, ErrNotSent) {
		return errors.Join(ErrTransport, ErrNotSent)
	}
	return ErrTransport
}

// doText may reconnect once for streaming requests only. A dial failure is
// eligible only before the HTTP transport acquired any connection (including
// a reused one). WroteRequest alone cannot rule out a partial write.
func (c *Client) doText(req *http.Request, stream bool) (*http.Response, string, error) {
	newBody := req.GetBody
	req.GetBody = nil // Never let net/http replay a billable POST.
	resp, dialFailed, err := c.doTextAttempt(req)
	if !dialFailed {
		return resp, "", err
	}
	if !stream || newBody == nil || req.Context().Err() != nil {
		return nil, "dial_before_connection", ErrNotSent
	}
	body, bodyErr := newBody()
	if bodyErr != nil {
		return nil, "dial_before_connection", ErrNotSent
	}
	retry := req.Clone(req.Context())
	retry.Body = body
	resp, _, err = c.doTextAttempt(retry)
	return resp, "transport_failed_after_dial_retry", err
}

func (c *Client) doTextAttempt(req *http.Request) (*http.Response, bool, error) {
	ctx := req.Context()
	closeBody := func() {
		if req.Body != nil {
			_ = req.Body.Close()
		}
	}
	if ctx.Err() != nil {
		closeBody()
		return nil, false, ErrNotSent
	}
	gate, _ := ctx.Value(requestGateKey{}).(RequestGate)
	if gate.BeforeAttempt != nil {
		if err := gate.BeforeAttempt(ctx); err != nil {
			closeBody()
			return nil, false, &requestGateError{cause: err}
		}
		if ctx.Err() != nil {
			closeBody()
			return nil, false, ErrNotSent
		}
	}
	var gotConn, startedAcquiring atomic.Bool
	trace := &httptrace.ClientTrace{
		GetConn: func(string) { startedAcquiring.Store(true) },
		GotConn: func(httptrace.GotConnInfo) { gotConn.Store(true) },
	}
	resp, err := c.http.Do(req.WithContext(httptrace.WithClientTrace(ctx, trace)))
	if resp != nil && resp.StatusCode == http.StatusTooManyRequests && gate.Observe429 != nil {
		gate.Observe429(ctx, retryAfterDuration(resp.Header.Get("Retry-After"), time.Now()))
	}
	var op *net.OpError
	if resp == nil && errors.As(err, &op) && op.Op == "dial" && startedAcquiring.Load() && !gotConn.Load() {
		return nil, true, ErrNotSent
	}
	return resp, false, err
}
