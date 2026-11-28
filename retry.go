package main

import (
	"context"
	"crypto/tls"
	"errors"
	"io"
	"math/rand/v2"
	"net"
	"net/http"
	"strconv"
	"time"
)

// maxAttempts bounds how often one request is tried before giving up.
const maxAttempts = 3

// retryBaseDelay is the first backoff step; a variable so tests can shorten it.
var retryBaseDelay = time.Second

// statusError is a non-200 HTTP response.
type statusError struct {
	op         string // what failed, e.g. "download"
	status     string
	code       int
	retryAfter time.Duration // wait the server asked for, 0 if none
}

func (e *statusError) Error() string { return e.op + " failed: " + e.status }

func newStatusError(op string, resp *http.Response) *statusError {
	return &statusError{op: op, status: resp.Status, code: resp.StatusCode, retryAfter: retryAfter(resp.Header)}
}

func retryAfter(h http.Header) time.Duration {
	v := h.Get("Retry-After")
	if secs, err := strconv.Atoi(v); err == nil && secs > 0 {
		return time.Duration(secs) * time.Second
	}
	if t, err := http.ParseTime(v); err == nil {
		return time.Until(t)
	}
	return 0
}

// refusal is an error for something vsixget declines to do on principle, such
// as leaving HTTPS; retrying cannot change the outcome.
type refusal string

func (r refusal) Error() string { return string(r) }

// errCorrupt marks a download that completed but is not a usable VSIX.
var errCorrupt = errors.New("downloaded file is not a valid VSIX")

// transient reports whether a failed request is worth retrying: rate-limit
// and server-side statuses, truncated or corrupt bodies, and network-level
// failures such as resets and timeouts. Cancellation, vsixget's own refusals,
// TLS verification failures, and unknown hosts are final.
func transient(ctx context.Context, err error) bool {
	if ctx.Err() != nil {
		return false
	}
	var se *statusError
	if errors.As(err, &se) {
		return se.code == http.StatusRequestTimeout || se.code == http.StatusTooManyRequests || se.code >= 500
	}
	var (
		refused refusal
		certErr *tls.CertificateVerificationError
		dnsErr  *net.DNSError
		netErr  net.Error
	)
	switch {
	case errors.As(err, &refused), errors.As(err, &certErr):
		return false
	case errors.As(err, &dnsErr):
		return !dnsErr.IsNotFound
	case errors.Is(err, errCorrupt), errors.Is(err, io.ErrUnexpectedEOF):
		return true
	}
	return errors.As(err, &netErr)
}

// retryFunc is told about each failed attempt that is about to be retried.
type retryFunc func(attempt int, err error)

// withRetry runs fn until it succeeds, fails permanently, or has been tried
// maxAttempts times, backing off exponentially between attempts.
func withRetry[T any](ctx context.Context, onRetry retryFunc, fn func() (T, error)) (T, error) {
	for attempt := 1; ; attempt++ {
		v, err := fn()
		if err == nil || attempt == maxAttempts || !transient(ctx, err) {
			return v, err
		}
		delay := retryBaseDelay << (attempt - 1)
		delay += rand.N(delay/2 + 1) // jitter, so parallel workers do not retry in lockstep
		var se *statusError
		if errors.As(err, &se) && se.retryAfter > delay {
			delay = min(se.retryAfter, time.Minute)
		}
		if onRetry != nil {
			onRetry(attempt, err)
		}
		select {
		case <-ctx.Done():
			return v, ctx.Err()
		case <-time.After(delay):
		}
	}
}
