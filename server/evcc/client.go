// Package evcc is a typed REST client for the upstream evcc API.
package evcc

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"time"
)

// Client talks to an evcc instance over its REST API.
type Client struct {
	baseURL string
	http    *http.Client
}

// New builds a Client. baseURL is the evcc base URL (e.g. http://evcc.local:7070).
func New(baseURL string, clients ...*http.Client) *Client {
	client := &http.Client{Timeout: 5 * time.Second}
	if len(clients) > 0 && clients[0] != nil {
		client = clients[0]
	}
	return &Client{
		baseURL: baseURL,
		http:    client,
	}
}

// LoadpointState mirrors the subset of fields evcc exposes for a loadpoint
// inside GET /api/state. Unknown fields are silently ignored by encoding/json.
type LoadpointState struct {
	Title               string  `json:"title"`
	Mode                string  `json:"mode"`
	Connected           bool    `json:"connected"`
	Charging            bool    `json:"charging"`
	Enabled             bool    `json:"enabled"`
	MaxCurrent          int     `json:"maxCurrent"`
	MinCurrent          int     `json:"minCurrent"`
	EffectiveMaxCurrent int     `json:"effectiveMaxCurrent"`
	OfferedCurrent      float64 `json:"offeredCurrent"`
	ChargePower         float64 `json:"chargePower"`
	ChargedEnergy       float64 `json:"chargedEnergy"`
	SessionEnergy       float64 `json:"sessionEnergy"`
	PhasesActive        int     `json:"phasesActive"`
	PhasesConfigured    int     `json:"phasesConfigured"`
	VehicleID           string  `json:"vehicleName"`
	VehicleTitle        string  `json:"vehicleTitle"`
	VehicleSoc          float64 `json:"vehicleSoc"`
	VehicleRange        float64 `json:"vehicleRange"`
	LimitSoc            int     `json:"limitSoc"`
}

// SiteState is the (subset of) payload returned by GET /api/state.
type SiteState struct {
	SiteTitle  string
	HomePower  float64
	PvPower    float64
	GridPower  float64
	BatterySoc float64
	Loadpoints []LoadpointState
}

type gridBlock struct {
	Power float64 `json:"power"`
}

type batteryBlock struct {
	Soc float64 `json:"soc"`
}

// rawSiteState is the wire-level representation. evcc returns the state
// object directly (no result envelope) at /api/state.
type rawSiteState struct {
	SiteTitle  string           `json:"siteTitle"`
	HomePower  float64          `json:"homePower"`
	PvPower    float64          `json:"pvPower"`
	Grid       gridBlock        `json:"grid"`
	Battery    batteryBlock     `json:"battery"`
	Loadpoints []LoadpointState `json:"loadpoints"`
}

// State returns the full evcc site state.
func (c *Client) State(ctx context.Context) (SiteState, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, c.baseURL+"/api/state", nil)
	if err != nil {
		return SiteState{}, fmt.Errorf("evcc: build state request: %w", err)
	}
	resp, err := c.http.Do(req)
	if err != nil {
		return SiteState{}, fmt.Errorf("evcc: get state: %w", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode/100 != 2 {
		return SiteState{}, fmt.Errorf("evcc: state status %d", resp.StatusCode)
	}
	body, err := io.ReadAll(resp.Body)
	if err != nil {
		return SiteState{}, fmt.Errorf("evcc: read state body: %w", err)
	}
	var raw rawSiteState
	if err := json.Unmarshal(body, &raw); err != nil {
		return SiteState{}, fmt.Errorf("evcc: decode state: %w", err)
	}
	// Diagnostic: per-loadpoint vehicle fields straight from the raw JSON.
	// This lets us tell apart "evcc returned them empty" from "we parsed
	// them wrong" the next time a status call disagrees with the browser.
	logRawLoadpointVehicles(body)
	return SiteState{
		SiteTitle:  raw.SiteTitle,
		HomePower:  raw.HomePower,
		PvPower:    raw.PvPower,
		GridPower:  raw.Grid.Power,
		BatterySoc: raw.Battery.Soc,
		Loadpoints: raw.Loadpoints,
	}, nil
}

// logRawLoadpointVehicles decodes only the loadpoints[] vehicle fields from
// the raw evcc JSON and emits one debug log line per loadpoint. It is a
// no-op when slog debug is off, except for the JSON re-decode cost.
func logRawLoadpointVehicles(body []byte) {
	if !slog.Default().Enabled(nil, slog.LevelDebug) {
		return
	}
	var probe struct {
		Loadpoints []map[string]any `json:"loadpoints"`
	}
	if err := json.Unmarshal(body, &probe); err != nil {
		return
	}
	for i, lp := range probe.Loadpoints {
		slog.Debug("evcc raw loadpoint vehicle fields",
			"index", i,
			"title", lp["title"],
			"connected", lp["connected"],
			"charging", lp["charging"],
			"vehicleName", lp["vehicleName"],
			"vehicleTitle", lp["vehicleTitle"],
			"vehicleDetectionActive", lp["vehicleDetectionActive"],
		)
	}
}

// ActiveLoadpoint picks the loadpoint to act on:
//  1. one currently charging,
//  2. else one with a connected vehicle,
//  3. else the first loadpoint (single-loadpoint setups / status views).
//
// Returns false only if the slice is empty.
func ActiveLoadpoint(lps []LoadpointState) (LoadpointState, bool) {
	if len(lps) == 0 {
		return LoadpointState{}, false
	}
	for _, lp := range lps {
		if lp.Charging {
			return lp, true
		}
	}
	for _, lp := range lps {
		if lp.Connected {
			return lp, true
		}
	}
	return lps[0], true
}
