package httpclient

import (
	"bytes"
	"context"
	"io"
	"net/http"
	"strings"
	"testing"
	"time"
)

type roundTripFunc func(*http.Request) (*http.Response, error)

func (f roundTripFunc) RoundTrip(req *http.Request) (*http.Response, error) {
	return f(req)
}

func TestRetryTransportReplaysBodyWithExponentialBackoff(t *testing.T) {
	statuses := []int{http.StatusInternalServerError, http.StatusTooManyRequests, http.StatusOK}
	var bodies []string
	var delays []time.Duration
	transport := &retryTransport{
		retries: 3,
		sleep:   3 * time.Second,
		base: roundTripFunc(func(req *http.Request) (*http.Response, error) {
			body, err := io.ReadAll(req.Body)
			if err != nil {
				t.Fatal(err)
			}
			bodies = append(bodies, string(body))
			status := statuses[len(bodies)-1]
			return &http.Response{
				StatusCode: status,
				Body:       io.NopCloser(strings.NewReader("response")),
				Request:    req,
			}, nil
		}),
		wait: func(_ context.Context, delay time.Duration) error {
			delays = append(delays, delay)
			return nil
		},
	}

	req, err := http.NewRequest(http.MethodPost, "http://example.com", bytes.NewBufferString("payload"))
	if err != nil {
		t.Fatal(err)
	}
	resp, err := transport.RoundTrip(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		t.Fatalf("status = %d, want 200", resp.StatusCode)
	}
	if got := strings.Join(bodies, ","); got != "payload,payload,payload" {
		t.Errorf("bodies = %q", got)
	}
	wantDelays := []time.Duration{3 * time.Second, 6 * time.Second}
	if len(delays) != len(wantDelays) {
		t.Fatalf("delays = %v, want %v", delays, wantDelays)
	}
	for i := range wantDelays {
		if delays[i] != wantDelays[i] {
			t.Errorf("delay[%d] = %v, want %v", i, delays[i], wantDelays[i])
		}
	}
}

func TestRetryTransportDoesNotRetryPermanentStatus(t *testing.T) {
	calls := 0
	transport := &retryTransport{
		retries: 3,
		sleep:   3 * time.Second,
		base: roundTripFunc(func(req *http.Request) (*http.Response, error) {
			calls++
			return &http.Response{
				StatusCode: http.StatusBadRequest,
				Body:       http.NoBody,
				Request:    req,
			}, nil
		}),
		wait: waitForDelay,
	}
	req, err := http.NewRequest(http.MethodGet, "http://example.com", nil)
	if err != nil {
		t.Fatal(err)
	}
	resp, err := transport.RoundTrip(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	if calls != 1 {
		t.Errorf("calls = %d, want 1", calls)
	}
}

func TestRetryTransportRetriesAttemptTimeout(t *testing.T) {
	calls := 0
	transport := &retryTransport{
		retries: 1,
		timeout: time.Millisecond,
		base: roundTripFunc(func(req *http.Request) (*http.Response, error) {
			calls++
			if calls == 1 {
				<-req.Context().Done()
				return nil, req.Context().Err()
			}
			return &http.Response{
				StatusCode: http.StatusOK,
				Body:       http.NoBody,
				Request:    req,
			}, nil
		}),
		wait: func(context.Context, time.Duration) error { return nil },
	}
	req, err := http.NewRequest(http.MethodGet, "http://example.com", nil)
	if err != nil {
		t.Fatal(err)
	}
	resp, err := transport.RoundTrip(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	if calls != 2 {
		t.Errorf("calls = %d, want 2", calls)
	}
}

func TestRetryTransportUsesContextAttemptTimeout(t *testing.T) {
	want := 50 * time.Millisecond
	transport := &retryTransport{
		timeout: time.Second,
		base: roundTripFunc(func(req *http.Request) (*http.Response, error) {
			deadline, ok := req.Context().Deadline()
			if !ok {
				t.Fatal("attempt context has no deadline")
			}
			remaining := time.Until(deadline)
			if remaining <= 0 || remaining > want {
				t.Errorf("attempt timeout = %v, want at most %v", remaining, want)
			}
			return &http.Response{StatusCode: http.StatusOK, Body: http.NoBody, Request: req}, nil
		}),
		wait: waitForDelay,
	}
	ctx := WithAttemptTimeout(context.Background(), want)
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, "http://example.com", nil)
	if err != nil {
		t.Fatal(err)
	}
	resp, err := transport.RoundTrip(req)
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
}
