package routes

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/HappyTobi/evcc-cos/server/charger"
	"github.com/HappyTobi/evcc-cos/server/config"
	"github.com/HappyTobi/evcc-cos/server/evcc"
)

type fakeEvcc struct {
	state evcc.SiteState
	err   error
}

func (f *fakeEvcc) State(ctx context.Context) (evcc.SiteState, error) {
	return f.state, f.err
}

type fakeCharger struct {
	name       string
	enabled    bool
	maxCurrent int
	state      string
	lastEnable bool
	lastUser   string
	lastAmps   int
}

func (f *fakeCharger) Name() string { return f.name }

func (f *fakeCharger) Status(_ context.Context) (charger.Status, error) {
	return charger.Status{Enabled: f.enabled, MaxCurrent: f.maxCurrent, State: f.state}, nil
}

func (f *fakeCharger) Enabled(_ context.Context) (bool, error) {
	return f.enabled, nil
}

func (f *fakeCharger) Enable(_ context.Context, on bool, user string) error {
	f.lastEnable = on
	f.lastUser = user
	f.enabled = on
	return nil
}

func (f *fakeCharger) MaxCurrent(_ context.Context, amps int) error {
	f.lastAmps = amps
	f.maxCurrent = amps
	return nil
}

func newTestServer(t *testing.T) (*httptest.Server, *fakeCharger) {
	t.Helper()
	fc := &fakeCharger{name: "warp1", enabled: true, maxCurrent: 16}
	cfg := config.Default()
	cfg.Chargers = []charger.Config{{
		Name: "warp1", Type: "warp", BaseURL: "http://x",
		User: "tobi", Password: "secret",
	}}
	cfg.Users = []config.User{{Name: "tobi", Car: "etron", Charger: "warp1"}}
	deps := Deps{
		Cfg: config.NewHolder(cfg),
		Evcc: &fakeEvcc{state: evcc.SiteState{
			Loadpoints: []evcc.LoadpointState{{
				Title:               "Warp1",
				Mode:                "pv",
				Connected:           true,
				Charging:            true,
				Enabled:             true,
				MaxCurrent:          16,
				EffectiveMaxCurrent: 16,
				ChargePower:         3500,
				PhasesActive:        3,
				VehicleID:           "etron",
				VehicleTitle:        "Audi Q6",
				VehicleSoc:          42,
			}},
		}},
		Chargers: map[string]charger.Charger{"warp1": fc},
	}
	mux := http.NewServeMux()
	Register(mux, deps)
	return httptest.NewServer(mux), fc
}

func TestStatusEndpoint(t *testing.T) {
	srv, _ := newTestServer(t)
	defer srv.Close()

	resp, err := http.Get(srv.URL + "/api/evcc/status?charger=warp1")
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != 200 {
		t.Fatalf("status = %d", resp.StatusCode)
	}
	var body struct {
		OK   bool       `json:"ok"`
		Data StatusData `json:"data"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&body); err != nil {
		t.Fatal(err)
	}
	if !body.OK || body.Data.Charger != "warp1" || body.Data.State != "C" {
		t.Fatalf("unexpected: %+v", body)
	}
	if body.Data.Car.User != "tobi" || body.Data.Car.Title != "Audi Q6" || body.Data.Car.Soc != 42 {
		t.Fatalf("unexpected car: %+v", body.Data.Car)
	}
}

func TestStatusMissingCharger(t *testing.T) {
	srv, _ := newTestServer(t)
	defer srv.Close()
	resp, err := http.Get(srv.URL + "/api/evcc/status")
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusBadRequest {
		t.Fatalf("status=%d, want 400", resp.StatusCode)
	}
}

func TestStatusUnknownCharger(t *testing.T) {
	srv, _ := newTestServer(t)
	defer srv.Close()
	resp, err := http.Get(srv.URL + "/api/evcc/status?charger=ghost")
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusNotFound {
		t.Fatalf("status=%d, want 404", resp.StatusCode)
	}
}

func TestEnableValidation(t *testing.T) {
	srv, _ := newTestServer(t)
	defer srv.Close()
	resp, err := http.Get(srv.URL + "/api/evcc/enable?charger=warp1&enable=banana")
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusBadRequest {
		t.Fatalf("status = %d, want 400", resp.StatusCode)
	}
}

func TestEnableResolvesUserFromVehicle(t *testing.T) {
	srv, fc := newTestServer(t)
	defer srv.Close()
	resp, err := http.Get(srv.URL + "/api/evcc/enable?charger=warp1&enable=true")
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if resp.StatusCode != 200 {
		t.Fatalf("status=%d", resp.StatusCode)
	}
	if fc.lastUser != "tobi" {
		t.Errorf("lastUser=%q, want tobi (resolved via vehicle)", fc.lastUser)
	}
}

func TestEnableExplicitUser(t *testing.T) {
	srv, fc := newTestServer(t)
	defer srv.Close()
	resp, err := http.Get(srv.URL + "/api/evcc/enable?charger=warp1&enable=true&user=tobi")
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if resp.StatusCode != 200 {
		t.Fatalf("status=%d", resp.StatusCode)
	}
	if !fc.lastEnable || fc.lastUser != "tobi" {
		t.Errorf("enable: %+v / user=%q", fc.lastEnable, fc.lastUser)
	}
}

func TestMaxCurrentBounds(t *testing.T) {
	srv, _ := newTestServer(t)
	defer srv.Close()
	for _, q := range []string{"", "current=0", "current=99", "current=abc"} {
		resp, err := http.Get(srv.URL + "/api/evcc/maxcurrent?charger=warp1&" + q)
		if err != nil {
			t.Fatal(err)
		}
		resp.Body.Close()
		if resp.StatusCode != http.StatusBadRequest {
			t.Fatalf("q=%q status=%d, want 400", q, resp.StatusCode)
		}
	}
}

func TestMaxCurrentApplies(t *testing.T) {
	srv, fc := newTestServer(t)
	defer srv.Close()
	resp, err := http.Get(srv.URL + "/api/evcc/maxcurrent?charger=warp1&current=12")
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if resp.StatusCode != 200 {
		t.Fatalf("status=%d", resp.StatusCode)
	}
	if fc.lastAmps != 12 {
		t.Errorf("lastAmps=%d", fc.lastAmps)
	}
}
