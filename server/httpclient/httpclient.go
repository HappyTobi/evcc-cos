// Package httpclient provides the shared outbound HTTP client.
package httpclient

import (
	"context"
	"io"
	"log/slog"
	"net/http"
	"time"
)

const requestTimeout = 5 * time.Second

// New returns an HTTP client that retries transient failures with exponential
// backoff. retries is the number of attempts after the initial request.
func New(retries int, sleep time.Duration) *http.Client {
	return &http.Client{
		Transport: &retryTransport{
			base:    http.DefaultTransport,
			retries: retries,
			sleep:   sleep,
			timeout: requestTimeout,
			wait:    waitForDelay,
		},
	}
}

type attemptTimeoutKey struct{}

// WithAttemptTimeout overrides the timeout for each HTTP attempt made with ctx.
func WithAttemptTimeout(ctx context.Context, timeout time.Duration) context.Context {
	return context.WithValue(ctx, attemptTimeoutKey{}, timeout)
}

type retryTransport struct {
	base    http.RoundTripper
	retries int
	sleep   time.Duration
	timeout time.Duration
	wait    func(context.Context, time.Duration) error
}

func (t *retryTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	for attempt := 0; ; attempt++ {
		current, err := requestForAttempt(req, attempt)
		if err != nil {
			return nil, err
		}
		cancel := func() {}
		timeout := t.timeout
		if override, ok := req.Context().Value(attemptTimeoutKey{}).(time.Duration); ok {
			timeout = override
		}
		if timeout > 0 {
			attemptCtx, attemptCancel := context.WithTimeout(req.Context(), timeout)
			current = current.Clone(attemptCtx)
			cancel = attemptCancel
		}
		resp, err := t.base.RoundTrip(current)
		if attempt == t.retries || !retryable(resp, err) || req.GetBody == nil && req.Body != nil {
			if resp != nil && resp.Body != nil {
				resp.Body = &cancelReadCloser{ReadCloser: resp.Body, cancel: cancel}
			} else {
				cancel()
			}
			return resp, err
		}
		if resp != nil && resp.Body != nil {
			_, _ = io.Copy(io.Discard, resp.Body)
			_ = resp.Body.Close()
		}
		cancel()

		delay := t.sleep * time.Duration(1<<attempt)
		slog.Debug("retrying HTTP request",
			"method", req.Method, "url", req.URL.String(),
			"attempt", attempt+1, "delay", delay, "err", err)
		if err := t.wait(req.Context(), delay); err != nil {
			return nil, err
		}
	}
}

type cancelReadCloser struct {
	io.ReadCloser
	cancel context.CancelFunc
}

func (b *cancelReadCloser) Close() error {
	err := b.ReadCloser.Close()
	b.cancel()
	return err
}

func requestForAttempt(req *http.Request, attempt int) (*http.Request, error) {
	if attempt == 0 || req.Body == nil {
		return req, nil
	}
	body, err := req.GetBody()
	if err != nil {
		return nil, err
	}
	clone := req.Clone(req.Context())
	clone.Body = body
	return clone, nil
}

func retryable(resp *http.Response, err error) bool {
	if err != nil {
		return true
	}
	return resp.StatusCode == http.StatusRequestTimeout ||
		resp.StatusCode == http.StatusTooManyRequests ||
		resp.StatusCode >= http.StatusInternalServerError
}

func waitForDelay(ctx context.Context, delay time.Duration) error {
	timer := time.NewTimer(delay)
	defer timer.Stop()
	select {
	case <-timer.C:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}
