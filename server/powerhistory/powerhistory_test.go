package powerhistory

import (
	"testing"
	"time"
)

func TestAddAndSamples(t *testing.T) {
	h := New(time.Hour)
	base := time.Now()
	h.Add(base, 1000)
	h.Add(base.Add(time.Second), 2000)

	s := h.Samples()
	if len(s) != 2 {
		t.Fatalf("len = %d, want 2", len(s))
	}
	if s[0].Watts != 1000 || s[1].Watts != 2000 {
		t.Errorf("unexpected samples: %+v", s)
	}
}

func TestPrunesOldSamples(t *testing.T) {
	h := New(time.Minute)
	now := time.Now()
	h.Add(now.Add(-2*time.Minute), 500) // outside window
	h.Add(now.Add(-30*time.Second), 700)
	h.Add(now, 900)

	s := h.Samples()
	if len(s) != 2 {
		t.Fatalf("len = %d, want 2 (oldest pruned)", len(s))
	}
	if s[0].Watts != 700 || s[1].Watts != 900 {
		t.Errorf("unexpected retained: %+v", s)
	}
}

func TestWindowDefault(t *testing.T) {
	if got := New(0).Window(); got != time.Hour {
		t.Errorf("default window = %v, want 1h", got)
	}
}
