// Package powerhistory keeps a rolling, in-memory series of charge-power
// samples (in watts) so the status web page can plot the last hour of
// charging speed without any external time-series store.
package powerhistory

import (
	"sync"
	"time"
)

// Sample is a single charge-power reading.
type Sample struct {
	Time  time.Time `json:"time"`
	Watts float64   `json:"watts"`
}

// History is a time-bounded ring of samples. It is safe for concurrent use.
type History struct {
	mu      sync.Mutex
	samples []Sample
	window  time.Duration
}

// New returns a History that retains samples for the given window (window
// <= 0 defaults to one hour).
func New(window time.Duration) *History {
	if window <= 0 {
		window = time.Hour
	}
	return &History{window: window}
}

// Add records a sample at time now with the given watts, dropping any
// samples older than the retention window.
func (h *History) Add(now time.Time, watts float64) {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.samples = append(h.samples, Sample{Time: now, Watts: watts})
	h.prune(now)
}

// prune drops samples older than the window. Caller must hold the lock.
func (h *History) prune(now time.Time) {
	cutoff := now.Add(-h.window)
	i := 0
	for i < len(h.samples) && h.samples[i].Time.Before(cutoff) {
		i++
	}
	if i > 0 {
		h.samples = append(h.samples[:0], h.samples[i:]...)
	}
}

// Samples returns a copy of the retained samples within the window,
// oldest first.
func (h *History) Samples() []Sample {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.prune(time.Now())
	out := make([]Sample, len(h.samples))
	copy(out, h.samples)
	return out
}

// Window returns the retention window.
func (h *History) Window() time.Duration {
	return h.window
}
