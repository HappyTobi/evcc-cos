// Package routes wires the /api/evcc/* HTTP handlers.
package routes

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"strconv"
	"strings"

	"github.com/HappyTobi/evcc-cos/server/charger"
	"github.com/HappyTobi/evcc-cos/server/config"
	"github.com/HappyTobi/evcc-cos/server/evcc"
	"github.com/HappyTobi/evcc-cos/server/utils"
)

// EvccClient is the subset of evcc.Client behaviour the handlers depend on.
type EvccClient interface {
	State(ctx context.Context) (evcc.SiteState, error)
}

// Deps groups the runtime dependencies needed by the handlers.
type Deps struct {
	Cfg      *config.Holder
	Evcc     EvccClient
	Chargers map[string]charger.Charger
}

// Register attaches all HTTP handlers to mux under /api/evcc/*.
//
// All endpoints accept ?charger=<name> to identify which configured charger
// to act on. Names are matched case-insensitively against config.chargers[].name.
func Register(mux *http.ServeMux, d Deps) {
	const prefix = "/api/evcc"
	mux.HandleFunc("GET "+prefix+"/status", d.status)
	mux.HandleFunc("GET "+prefix+"/enabled", d.enabled)
	mux.HandleFunc("GET "+prefix+"/enable", d.enable)
	mux.HandleFunc("GET "+prefix+"/maxcurrent", d.maxCurrent)
}

// StatusData is the response body of /status.
//
// /status is sourced from the charger directly (Charger.Status), not from
// evcc. `state` is the IEC 61851 letter (A..F) reported by the charger so
// evcc's `custom` charger can read it via `jq: .data.state`.
type StatusData struct {
	Charger    string `json:"charger"`
	State      string `json:"state,omitempty"`
	Enabled    bool   `json:"enabled"`
	MaxCurrent int    `json:"maxCurrent"`
}

var (
	errMissingCharger = errors.New("charger query parameter required")
	errUnknownCharger = errors.New("charger not configured")
)

// resolved bundles the data the handlers need after parsing ?charger=<name>.
type resolved struct {
	cfgName string              // case-corrected name from config
	charger charger.Charger     // configured charger (never nil on success)
	lp      evcc.LoadpointState // matching evcc loadpoint (zero if not found)
	hasLp   bool
}

// findCharger reads ?charger=<name> from r and looks up the matching
// configured charger. It does NOT call evcc.
func (d Deps) findCharger(r *http.Request) (resolved, int, error) {
	name := strings.TrimSpace(r.URL.Query().Get("charger"))
	if name == "" {
		return resolved{}, http.StatusBadRequest, errMissingCharger
	}
	for k, c := range d.Chargers {
		if strings.EqualFold(k, name) {
			slog.Debug("charger resolved", "query", name, "name", k)
			return resolved{cfgName: k, charger: c}, 0, nil
		}
	}
	return resolved{}, http.StatusNotFound, fmt.Errorf("%w: %q", errUnknownCharger, name)
}

// resolveCharger does findCharger plus an evcc state lookup to attach the
// matching loadpoint (used by handlers that need vehicle context, e.g. enable).
func (d Deps) resolveCharger(r *http.Request) (resolved, int, error) {
	rs, code, err := d.findCharger(r)
	if err != nil {
		return rs, code, err
	}
	st, err := d.Evcc.State(r.Context())
	if err != nil {
		return rs, http.StatusBadGateway, fmt.Errorf("evcc upstream: %w", err)
	}
	slog.Debug("evcc state fetched", "loadpoints", len(st.Loadpoints))
	for _, lp := range st.Loadpoints {
		if strings.EqualFold(lp.Title, rs.cfgName) {
			slog.Debug("loadpoint matched",
				"charger", rs.cfgName,
				"title", lp.Title,
				"connected", lp.Connected,
				"charging", lp.Charging,
				"vehicle", lp.VehicleID,
			)
			rs.lp = lp
			rs.hasLp = true
			return rs, 0, nil
		}
	}
	slog.Debug("no loadpoint matched", "charger", rs.cfgName)
	return rs, 0, nil
}

func (d Deps) status(w http.ResponseWriter, r *http.Request) {
	rs, code, err := d.findCharger(r)
	if err != nil {
		utils.WriteErr(w, code, err)
		return
	}
	st, cerr := rs.charger.Status(r.Context())
	if cerr != nil {
		slog.Warn("charger status failed", "charger", rs.cfgName, "err", cerr)
		utils.WriteErr(w, http.StatusBadGateway, cerr)
		return
	}
	utils.WriteOK(w, StatusData{
		Charger:    rs.cfgName,
		State:      st.State,
		Enabled:    st.Enabled,
		MaxCurrent: st.MaxCurrent,
	})
}

func (d Deps) enabled(w http.ResponseWriter, r *http.Request) {
	rs, code, err := d.findCharger(r)
	if err != nil {
		utils.WriteErr(w, code, err)
		return
	}
	on, cerr := rs.charger.Enabled(r.Context())
	if cerr != nil {
		utils.WriteErr(w, http.StatusBadGateway, cerr)
		return
	}
	utils.WriteOK(w, map[string]bool{"enabled": on})
}

func (d Deps) enable(w http.ResponseWriter, r *http.Request) {
	rs, code, err := d.resolveCharger(r)
	if err != nil {
		utils.WriteErr(w, code, err)
		return
	}
	raw := r.URL.Query().Get("enable")
	on, err := strconv.ParseBool(raw)
	if err != nil {
		utils.WriteErr(w, http.StatusBadRequest, fmt.Errorf("enable must be true or false"))
		return
	}

	user := d.resolveUser(rs.cfgName, r.URL.Query().Get("user"), rs.lp)
	slog.Debug("enable resolved user",
		"charger", rs.cfgName,
		"user", user,
		"on", on,
		"queryUser", r.URL.Query().Get("user"),
		"vehicle", rs.lp.VehicleID,
	)
	if on && user == "" {
		utils.WriteErr(w, http.StatusBadRequest,
			fmt.Errorf("user query parameter required when enable=true"))
		return
	}

	if cerr := rs.charger.Enable(r.Context(), on, user); cerr != nil {
		slog.Warn("charger enable failed", "charger", rs.cfgName, "err", cerr)
		utils.WriteErr(w, http.StatusBadGateway, cerr)
		return
	}
	utils.WriteOK(w, map[string]bool{"enabled": on})
}

func (d Deps) maxCurrent(w http.ResponseWriter, r *http.Request) {
	raw := r.URL.Query().Get("current")
	amps, err := strconv.Atoi(raw)
	if err != nil || amps < 6 || amps > 32 {
		utils.WriteErr(w, http.StatusBadRequest, fmt.Errorf("current must be an integer in [6,32]"))
		return
	}
	rs, code, rerr := d.findCharger(r)
	if rerr != nil {
		utils.WriteErr(w, code, rerr)
		return
	}
	if cerr := rs.charger.MaxCurrent(r.Context(), amps); cerr != nil {
		slog.Warn("charger maxcurrent failed", "charger", rs.cfgName, "amps", amps, "err", cerr)
		utils.WriteErr(w, http.StatusBadGateway, cerr)
		return
	}
	slog.Debug("charger maxcurrent applied", "charger", rs.cfgName, "amps", amps)
	utils.WriteOK(w, map[string]int{"maxCurrent": amps})
}

// resolveUser returns the user name to pass to the charger (e.g. for WARP
// NFC tag injection). Resolution order:
//  1. explicit ?user=<name> from the query → match config.users[].name
//  2. the user that owns the loadpoint's connected vehicle
//
// The returned string is the user.Name from config (so it matches the
// charger-side username convention), or the raw query value when no config
// match exists.
func (d Deps) resolveUser(chargerName, queryUser string, lp evcc.LoadpointState) string {
	cfg := d.Cfg.Get()
	if cfg == nil {
		return queryUser
	}
	var u *config.User
	if queryUser != "" {
		u = cfg.FindUser(queryUser)
	}
	if u == nil && lp.VehicleID != "" {
		u = cfg.FindUserByCar(lp.VehicleID)
	}
	if u == nil {
		return queryUser
	}
	if u.Charger != "" && !strings.EqualFold(u.Charger, chargerName) {
		return queryUser
	}
	return u.Name
}
