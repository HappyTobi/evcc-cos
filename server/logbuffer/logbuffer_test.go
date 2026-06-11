package logbuffer

import (
	"bytes"
	"context"
	"log/slog"
	"testing"
)

func TestBufferRetainsMostRecent(t *testing.T) {
	b := New(3)
	buf := &bytes.Buffer{}
	h := NewHandler(slog.NewTextHandler(buf, nil), b)
	log := slog.New(h)

	for i := 0; i < 5; i++ {
		log.Info("msg", "n", i)
	}

	entries := b.Entries()
	if len(entries) != 3 {
		t.Fatalf("len = %d, want 3 (ring capped)", len(entries))
	}
	// Oldest-first; the first two (n=0,1) should have been dropped.
	if entries[0].Attrs["n"] != "2" || entries[2].Attrs["n"] != "4" {
		t.Errorf("unexpected retained order: %+v", entries)
	}
	if entries[0].Level != "INFO" || entries[0].Message != "msg" {
		t.Errorf("unexpected entry: %+v", entries[0])
	}
	// The inner handler must still receive every record.
	if got := bytes.Count(buf.Bytes(), []byte("msg=msg")); got != 5 {
		t.Errorf("inner handler saw %d records, want 5", got)
	}
}

func TestHandlerWithAttrsCaptured(t *testing.T) {
	b := New(10)
	h := NewHandler(slog.NewTextHandler(&bytes.Buffer{}, nil), b)
	log := slog.New(h).With("charger", "warp")
	log.Warn("boom", "code", 502)

	entries := b.Entries()
	if len(entries) != 1 {
		t.Fatalf("len = %d", len(entries))
	}
	e := entries[0]
	if e.Level != "WARN" || e.Attrs["charger"] != "warp" || e.Attrs["code"] != "502" {
		t.Errorf("unexpected entry: %+v", e)
	}
}

func TestEnabledDelegates(t *testing.T) {
	b := New(2)
	h := NewHandler(slog.NewTextHandler(&bytes.Buffer{}, &slog.HandlerOptions{Level: slog.LevelWarn}), b)
	if h.Enabled(context.Background(), slog.LevelInfo) {
		t.Error("info should be disabled when inner is warn-only")
	}
	if !h.Enabled(context.Background(), slog.LevelError) {
		t.Error("error should be enabled")
	}
}
