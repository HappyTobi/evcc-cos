package warp

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/HappyTobi/evcc-cos/server/charger"
)

func makePackedUsernames(names ...string) []byte {
	out := make([]byte, 0, len(names)*64)
	for _, n := range names {
		buf := make([]byte, 32)
		copy(buf, n)
		out = append(out, buf...)
		out = append(out, make([]byte, 32)...)
	}
	return out
}

type warpFixture struct {
	t            *testing.T
	srv          *httptest.Server
	externalCurr int
	clearOnDis   bool
	usernames    []string
	authTags     []userTag
	seenTags     []seenTag
	calls        []string
}

func newWarpFixture(t *testing.T) *warpFixture {
	t.Helper()
	f := &warpFixture{
		t:         t,
		usernames: []string{"tobi"},
		authTags:  []userTag{{UserID: 0, Type: 0, ID: "ABCD1234"}},
		seenTags:  []seenTag{{Type: 0, ID: "ABCD1234", LastSeen: 1}},
	}
	f.srv = httptest.NewServer(http.HandlerFunc(f.serve))
	return f
}

func (f *warpFixture) serve(w http.ResponseWriter, r *http.Request) {
	f.calls = append(f.calls, r.Method+" "+r.URL.Path)
	switch r.URL.Path {
	case "/evse/state":
		_ = json.NewEncoder(w).Encode(map[string]any{"iec61851_state": float64(2)})
	case "/evse/external_current":
		switch r.Method {
		case http.MethodGet:
			_ = json.NewEncoder(w).Encode(externalCurrent{Current: f.externalCurr})
		case http.MethodPost:
			var ec externalCurrent
			_ = json.NewDecoder(r.Body).Decode(&ec)
			f.externalCurr = ec.Current
		}
	case "/evse/external_clear_on_disconnect":
		switch r.Method {
		case http.MethodGet:
			_ = json.NewEncoder(w).Encode(clearOnDisconnect{Enabled: f.clearOnDis})
		case http.MethodPost:
			var cd clearOnDisconnect
			_ = json.NewDecoder(r.Body).Decode(&cd)
			f.clearOnDis = cd.Enabled
		}
	case "/evse/stop_charging", "/evse/start_charging":
		// no-op
	case "/users/all_usernames":
		_, _ = w.Write(makePackedUsernames(f.usernames...))
	case "/nfc/config":
		_ = json.NewEncoder(w).Encode(authorizedTags{Tags: f.authTags})
	case "/nfc/seen_tags":
		_ = json.NewEncoder(w).Encode(f.seenTags)
	case "/nfc/inject_tag_start", "/nfc/inject_tag_stop":
		_, _ = io.Copy(io.Discard, r.Body)
	default:
		http.NotFound(w, r)
	}
}

func newCharger(t *testing.T, base string) charger.Charger {
	t.Helper()
	c, err := New(charger.Config{Name: "warp1", Type: "warp", BaseURL: base})
	if err != nil {
		t.Fatal(err)
	}
	return c
}

func TestWarpStatusAndMaxCurrent(t *testing.T) {
	f := newWarpFixture(t)
	defer f.srv.Close()
	c := newCharger(t, f.srv.URL)

	if err := c.MaxCurrent(context.Background(), 12); err != nil {
		t.Fatal(err)
	}
	if f.externalCurr != 12000 {
		t.Errorf("externalCurr=%d, want 12000", f.externalCurr)
	}

	st, err := c.Status(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if !st.Enabled || st.MaxCurrent != 12 || st.State != "C" {
		t.Errorf("status=%+v", st)
	}
}

func TestWarpEnableInjectsTagForUser(t *testing.T) {
	f := newWarpFixture(t)
	defer f.srv.Close()
	c := newCharger(t, f.srv.URL)

	if err := c.MaxCurrent(context.Background(), 10); err != nil {
		t.Fatal(err)
	}
	if err := c.Enable(context.Background(), true, "tobi"); err != nil {
		t.Fatal(err)
	}
	if !f.clearOnDis {
		t.Error("clear_on_disconnect was not enabled")
	}
	hasInjectStart := false
	hasStartCharging := false
	for _, call := range f.calls {
		if strings.Contains(call, "PUT /nfc/inject_tag_start") {
			hasInjectStart = true
		}
		if strings.Contains(call, "PUT /evse/start_charging") {
			hasStartCharging = true
		}
	}
	if !hasInjectStart {
		t.Errorf("inject_tag_start not called: %v", f.calls)
	}
	if !hasStartCharging {
		t.Errorf("evse/start_charging not called: %v", f.calls)
	}
}

func TestWarpEnableUnknownUser(t *testing.T) {
	f := newWarpFixture(t)
	defer f.srv.Close()
	c := newCharger(t, f.srv.URL)
	if err := c.Enable(context.Background(), true, "ghost"); err == nil {
		t.Fatal("expected error for unknown user")
	}
}

func TestWarpEnableFalseStops(t *testing.T) {
	f := newWarpFixture(t)
	defer f.srv.Close()
	c := newCharger(t, f.srv.URL)

	if err := c.Enable(context.Background(), false, ""); err != nil {
		t.Fatal(err)
	}
	hasStop := false
	for _, call := range f.calls {
		if strings.Contains(call, "PUT /nfc/inject_tag_stop") {
			hasStop = true
		}
	}
	if !hasStop {
		t.Errorf("inject_tag_stop not called: %v", f.calls)
	}
}

func TestWarpDigestAuthRetry(t *testing.T) {
	calls := 0
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls++
		if r.Header.Get("Authorization") == "" {
			w.Header().Set("Www-Authenticate", `Digest realm="warp", nonce="abc", qop="auth"`)
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		_ = json.NewEncoder(w).Encode(externalCurrent{Current: 16000})
	}))
	defer srv.Close()

	c, err := New(charger.Config{Name: "warp1", Type: "warp", BaseURL: srv.URL, User: "u", Password: "p"})
	if err != nil {
		t.Fatal(err)
	}
	on, err := c.Enabled(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if !on {
		t.Error("expected enabled=true")
	}
	if calls != 2 {
		t.Errorf("expected 2 calls (challenge + authed), got %d", calls)
	}
}
