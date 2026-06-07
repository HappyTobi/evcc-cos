package evcc

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"
)

func TestActiveLoadpoint(t *testing.T) {
	cases := []struct {
		name      string
		input     []LoadpointState
		wantTitle string
		wantOK    bool
	}{
		{"empty", nil, "", false},
		{
			"prefers charging",
			[]LoadpointState{
				{Title: "a", Connected: true},
				{Title: "b", Connected: true, Charging: true},
			},
			"b", true,
		},
		{
			"falls back to connected",
			[]LoadpointState{
				{Title: "a"},
				{Title: "b", Connected: true},
			},
			"b", true,
		},
		{
			"falls back to first when none connected",
			[]LoadpointState{
				{Title: "a"},
				{Title: "b"},
			},
			"a", true,
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got, ok := ActiveLoadpoint(tc.input)
			if ok != tc.wantOK {
				t.Fatalf("ok = %v, want %v", ok, tc.wantOK)
			}
			if got.Title != tc.wantTitle {
				t.Fatalf("title = %q, want %q", got.Title, tc.wantTitle)
			}
		})
	}
}

// Sample trimmed from a real evcc /api/state response. The structure is the
// raw site state object (no result envelope).
const sampleState = `{
  "siteTitle": "Home",
  "homePower": 288,
  "pvPower": 2745,
  "grid": {"power": -221},
  "battery": {"soc": 57},
  "loadpoints": [{
    "title": "Warp",
    "mode": "pv",
    "connected": false,
    "charging": false,
    "enabled": false,
    "maxCurrent": 16,
    "minCurrent": 7,
    "effectiveMaxCurrent": 16,
    "offeredCurrent": 0,
    "chargePower": 0,
    "chargedEnergy": 241.493,
    "sessionEnergy": 241.493,
    "phasesActive": 3,
    "phasesConfigured": 3,
    "vehicleName": "etron",
    "vehicleTitle": "Audi Q6",
    "vehicleSoc": 0,
    "vehicleRange": 0,
    "limitSoc": 0
  }]
}`

func TestStateParsesRealPayload(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/api/state" {
			t.Errorf("path=%q", r.URL.Path)
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(sampleState))
	}))
	defer srv.Close()

	c := New(srv.URL)
	st, err := c.State(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if st.SiteTitle != "Home" {
		t.Errorf("siteTitle=%q", st.SiteTitle)
	}
	if st.HomePower != 288 || st.PvPower != 2745 || st.GridPower != -221 || st.BatterySoc != 57 {
		t.Errorf("site metrics: %+v", st)
	}
	if len(st.Loadpoints) != 1 {
		t.Fatalf("loadpoints = %d", len(st.Loadpoints))
	}
	lp := st.Loadpoints[0]
	if lp.Title != "Warp" || lp.Mode != "pv" || lp.MaxCurrent != 16 ||
		lp.PhasesActive != 3 || lp.VehicleID != "etron" || lp.VehicleTitle != "Audi Q6" {
		t.Errorf("loadpoint: %+v", lp)
	}
}

// Real-shape evcc loadpoint payload (auto-generated db:XX names, lots of
// extra fields). Regression guard for the field-mapping the upstream uses
// in the wild — confirms vehicleName/vehicleTitle still land on
// VehicleID/VehicleTitle even when surrounded by many sibling fields.
const sampleStateFull = `{
  "siteTitle": "Home",
  "homePower": 2547,
  "pvPower": 0,
  "grid": {"power": -1},
  "battery": {"soc": 83},
  "loadpoints": [{
    "batteryBoost": false,
    "chargerStatusReason": "unknown",
    "charging": false,
    "connected": true,
    "enabled": true,
    "maxCurrent": 16,
    "minCurrent": 7,
    "mode": "now",
    "name": "db:12",
    "offeredCurrent": 16,
    "phasesActive": 3,
    "phasesConfigured": 3,
    "title": "Warp",
    "vehicleClimaterActive": null,
    "vehicleDetectionActive": false,
    "vehicleLimitSoc": 0,
    "vehicleName": "db:13",
    "vehicleOdometer": 0,
    "vehicleRange": 0,
    "vehicleSoc": 0,
    "vehicleTitle": "Audi",
    "vehicleWelcomeActive": false
  }]
}`

func TestStateParsesFullLoadpointPayload(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(sampleStateFull))
	}))
	defer srv.Close()

	st, err := New(srv.URL).State(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if len(st.Loadpoints) != 1 {
		t.Fatalf("loadpoints = %d", len(st.Loadpoints))
	}
	lp := st.Loadpoints[0]
	if lp.Title != "Warp" || !lp.Connected {
		t.Errorf("loadpoint header: %+v", lp)
	}
	if lp.VehicleID != "db:13" {
		t.Errorf("VehicleID = %q, want db:13", lp.VehicleID)
	}
	if lp.VehicleTitle != "Audi" {
		t.Errorf("VehicleTitle = %q, want Audi", lp.VehicleTitle)
	}
}
