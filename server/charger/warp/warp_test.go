package warp

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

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
	pdfBody      []byte
	pdfRequest   chargeTrackerPDFRequest
	pdfKeys      int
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
	case "/charge_tracker/pdf":
		var fields map[string]any
		body, _ := io.ReadAll(r.Body)
		_ = json.Unmarshal(body, &fields)
		f.pdfKeys = len(fields)
		_ = json.Unmarshal(body, &f.pdfRequest)
		_, _ = w.Write(f.pdfBody)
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

func TestInvoiceUsesNativeWARPAPI(t *testing.T) {
	f := newWarpFixture(t)
	defer f.srv.Close()
	f.pdfBody = []byte("%PDF-native")
	location := time.FixedZone("CEST", 2*60*60)
	from := time.Date(2026, time.August, 1, 14, 37, 0, 0, location)
	to := time.Date(2026, time.August, 31, 22, 15, 0, 0, location)

	built, err := New(charger.Config{Name: "warp", Type: "warp", BaseURL: f.srv.URL})
	if err != nil {
		t.Fatal(err)
	}
	source, ok := built.(charger.InvoiceSource)
	if !ok {
		t.Fatal("WARP charger does not implement InvoiceSource")
	}
	pdf, err := source.Invoice(context.Background(), from, to)
	if err != nil {
		t.Fatal(err)
	}
	if string(pdf) != "%PDF-native" {
		t.Errorf("pdf = %q", pdf)
	}
	if got := strings.Join(f.calls, ","); !strings.Contains(got, "PUT /charge_tracker/pdf") {
		t.Errorf("calls = %s", got)
	}
	want := chargeTrackerPDFRequest{
		APINotFinalAcknowledged: true,
		Language:                1,
		StartTimestampMinute:    29758920,
		EndTimestampMinute:      29802120,
		UserFilter:              -2,
		Letterhead:              "",
	}
	if f.pdfRequest != want || f.pdfKeys != 6 {
		t.Errorf("request = %+v (%d keys), want %+v (6 keys)", f.pdfRequest, f.pdfKeys, want)
	}
}

func TestInvoiceRejectsInvalidPDF(t *testing.T) {
	f := newWarpFixture(t)
	defer f.srv.Close()
	f.pdfBody = []byte("not a pdf")
	built, err := New(charger.Config{Name: "warp", Type: "warp", BaseURL: f.srv.URL})
	if err != nil {
		t.Fatal(err)
	}
	source := built.(charger.InvoiceSource)
	from := time.Date(2026, time.August, 1, 0, 0, 0, 0, time.UTC)
	if _, err := source.Invoice(context.Background(), from, from.AddDate(0, 1, 0)); err == nil {
		t.Fatal("expected invalid PDF error")
	}
}
