package routes

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/HappyTobi/evcc-cos/server/charger"
	"github.com/HappyTobi/evcc-cos/server/config"
	"github.com/HappyTobi/evcc-cos/server/evcc"
	"github.com/HappyTobi/evcc-cos/server/logbuffer"
	"github.com/HappyTobi/evcc-cos/server/powerhistory"
)

func newWebServer(t *testing.T) *httptest.Server {
	t.Helper()
	fc := &fakeCharger{name: "warp", enabled: true, maxCurrent: 16, state: "C"}
	cfg := config.Default()
	cfg.Chargers = []charger.Config{{Name: "warp", Type: "warp", BaseURL: "http://x"}}
	cfg.Users = []config.User{{Name: "tobi", Car: "Audi", Charger: "warp", Selector: config.SelectorTitle}}
	logs := logbuffer.New(10)
	power := powerhistory.New(time.Hour)
	power.Add(time.Now().Add(-time.Minute), 3500)
	power.Add(time.Now(), 11040)
	deps := Deps{
		Cfg: config.NewHolder(cfg),
		Evcc: &fakeEvcc{state: evcc.SiteState{
			Loadpoints: []evcc.LoadpointState{{
				Title: "Warp", Connected: true, Charging: true,
				VehicleID: "db:13", VehicleTitle: "Audi",
			}},
		}},
		Chargers: map[string]charger.Charger{"warp": fc},
		Logs:     logs,
		Power:    power,
	}
	mux := http.NewServeMux()
	Register(mux, deps)
	return httptest.NewServer(mux)
}

func TestWebRootServesHTML(t *testing.T) {
	srv := newWebServer(t)
	defer srv.Close()

	resp, err := http.Get(srv.URL + "/")
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != 200 {
		t.Fatalf("status = %d", resp.StatusCode)
	}
	if ct := resp.Header.Get("Content-Type"); !strings.HasPrefix(ct, "text/html") {
		t.Errorf("content-type = %q", ct)
	}
	buf := make([]byte, 256)
	n, _ := resp.Body.Read(buf)
	if !strings.Contains(string(buf[:n]), "<!doctype html") {
		t.Errorf("body did not start with doctype: %q", string(buf[:n]))
	}
}

func TestWebRootGroupsExternalLinks(t *testing.T) {
	srv := newWebServer(t)
	defer srv.Close()

	resp, err := http.Get(srv.URL + "/")
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(resp.Body)
	if err != nil {
		t.Fatal(err)
	}
	html := string(body)
	for _, want := range []string{`<h3>Open</h3>`, `id="openLinks"`, `id="cEvccLink"`, `id="chargerLinks"`} {
		if !strings.Contains(html, want) {
			t.Errorf("dashboard missing %s", want)
		}
	}
	if strings.Index(html, `id="cEvccLink"`) < strings.Index(html, `id="openLinks"`) {
		t.Error("evcc link must be inside the Open section")
	}
}

func TestWebServesSVGAsset(t *testing.T) {
	srv := newWebServer(t)
	defer srv.Close()

	resp, err := http.Get(srv.URL + "/assets/audiq6.png")
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != 200 {
		t.Fatalf("status = %d", resp.StatusCode)
	}
	if ct := resp.Header.Get("Content-Type"); !strings.Contains(ct, "png") {
		t.Errorf("content-type = %q, want png", ct)
	}
}

func TestWebServesPolestarAsset(t *testing.T) {
	srv := newWebServer(t)
	defer srv.Close()

	resp, err := http.Get(srv.URL + "/assets/polestar2.png")
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != 200 {
		t.Fatalf("status = %d", resp.StatusCode)
	}
	if ct := resp.Header.Get("Content-Type"); !strings.Contains(ct, "png") {
		t.Errorf("content-type = %q, want png", ct)
	}
}

func TestWebUnknownAsset404(t *testing.T) {
	srv := newWebServer(t)
	defer srv.Close()
	resp, err := http.Get(srv.URL + "/assets/nope.png")
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusNotFound {
		t.Fatalf("status = %d, want 404", resp.StatusCode)
	}
}

func TestWebOverview(t *testing.T) {
	srv := newWebServer(t)
	defer srv.Close()

	resp, err := http.Get(srv.URL + "/api/web/overview")
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != 200 {
		t.Fatalf("status = %d", resp.StatusCode)
	}
	var body struct {
		OK   bool        `json:"ok"`
		Data WebOverview `json:"data"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&body); err != nil {
		t.Fatal(err)
	}
	if !body.OK {
		t.Fatal("ok = false")
	}
	if body.Data.Version.Version == "" {
		t.Error("version missing")
	}
	if !body.Data.Evcc.Reachable || body.Data.Evcc.Loadpoints != 1 {
		t.Errorf("evcc summary: %+v", body.Data.Evcc)
	}
	if body.Data.Evcc.BaseURL == "" {
		t.Error("evcc baseUrl missing")
	}
	if len(body.Data.Chargers) != 1 {
		t.Fatalf("chargers = %d", len(body.Data.Chargers))
	}
	c := body.Data.Chargers[0]
	if c.Name != "warp" || !c.Online || c.State != "C" || c.MaxCurrent != 16 {
		t.Errorf("charger summary: %+v", c)
	}
	if c.BaseURL != "http://x" {
		t.Errorf("charger baseUrl = %q, want http://x", c.BaseURL)
	}
	if c.Match == nil || !c.Match.Matched || c.Match.User != "tobi" {
		t.Errorf("match: %+v", c.Match)
	}
	if c.Vehicle == nil || c.Vehicle.Title != "Audi" {
		t.Errorf("vehicle: %+v", c.Vehicle)
	}
}

func TestWebLogs(t *testing.T) {
	srv := newWebServer(t)
	defer srv.Close()

	resp, err := http.Get(srv.URL + "/api/web/logs")
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != 200 {
		t.Fatalf("status = %d", resp.StatusCode)
	}
	var body struct {
		OK   bool    `json:"ok"`
		Data WebLogs `json:"data"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&body); err != nil {
		t.Fatal(err)
	}
	if !body.OK {
		t.Fatal("ok = false")
	}
	// Entries is non-nil (empty slice) even with no logs captured.
	if body.Data.Entries == nil {
		t.Error("entries should be non-nil")
	}
}

func TestWebPower(t *testing.T) {
	srv := newWebServer(t)
	defer srv.Close()

	resp, err := http.Get(srv.URL + "/api/web/power")
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != 200 {
		t.Fatalf("status = %d", resp.StatusCode)
	}
	var body struct {
		OK   bool     `json:"ok"`
		Data WebPower `json:"data"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&body); err != nil {
		t.Fatal(err)
	}
	if !body.OK {
		t.Fatal("ok = false")
	}
	if body.Data.WindowSeconds != 3600 {
		t.Errorf("windowSeconds = %d, want 3600", body.Data.WindowSeconds)
	}
	if len(body.Data.Samples) != 2 {
		t.Fatalf("samples = %d, want 2", len(body.Data.Samples))
	}
	if body.Data.Samples[1].Watts != 11040 {
		t.Errorf("latest watts = %v, want 11040", body.Data.Samples[1].Watts)
	}
}
