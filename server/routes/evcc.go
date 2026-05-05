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

// CarInfo is the shape returned for the connected car.
type CarInfo struct {
	ID    string `json:"id"`
	Title string `json:"title,omitempty"`
	User  string `json:"user,omitempty"`
	Soc   int    `json:"soc"`
	Range int    `json:"range"`
}

// StatusData is the response body of /status.
//
// `state` is the IEC 61851 state letter (A..F) for evcc compatibility:
// evcc's `custom` charger expects this single-letter status field.
type StatusData struct {
	Charger     string  `json:"charger"`
	State       string  `json:"state,omitempty"`
	Mode        string  `json:"mode"`
	Connected   bool    `json:"connected"`
	Charging    bool    `json:"charging"`
	Enabled     bool    `json:"enabled"`
	MaxCurrent  int     `json:"maxCurrent"`
	ChargePower float64 `json:"chargePower"`
	Phases      int     `json:"phases"`
	Car         CarInfo `json:"car"`
}

var (
	errMissingCharger = errors.New("charger query parameter required")
	errUnknownCharger = errors.New("charger not configured")
)

// resolved bundles the data the handlers need after parsing ?charger=<name>.
type resolved struct {
	cfgName string              // case-corrected name from config
	charger charger.Charger     // configured charger (may be nil)
	lp      evcc.LoadpointState // matching evcc loadpoint (zero if not found)
	hasLp   bool
}

// resolveCharger reads ?charger=<name> from r, looks up the matching configured
// charger, and the matching evcc loadpoint by case-insensitive title.
func (d Deps) resolveCharger(r *http.Request) (resolved, int, error) {
	name := strings.TrimSpace(r.URL.Query().Get("charger"))
	if name == "" {
		return resolved{}, http.StatusBadRequest, errMissingCharger
	}

	var match charger.Charger
	var cfgName string
	for k, c := range d.Chargers {
		if strings.EqualFold(k, name) {
			match = c
			cfgName = k
			break
		}
	}
	if match == nil {
		return resolved{}, http.StatusNotFound, fmt.Errorf("%w: %q", errUnknownCharger, name)
	}
	slog.Debug("charger resolved", "query", name, "name", cfgName)

	st, err := d.Evcc.State(r.Context())
	if err != nil {
		return resolved{cfgName: cfgName, charger: match}, http.StatusBadGateway,
			fmt.Errorf("evcc upstream: %w", err)
	}
	slog.Debug("evcc state fetched", "loadpoints", len(st.Loadpoints))
	for _, lp := range st.Loadpoints {
		if strings.EqualFold(lp.Title, cfgName) {
			slog.Debug("loadpoint matched",
				"charger", cfgName,
				"title", lp.Title,
				"connected", lp.Connected,
				"charging", lp.Charging,
				"vehicle", lp.VehicleID,
			)
			return resolved{cfgName: cfgName, charger: match, lp: lp, hasLp: true}, 0, nil
		}
	}
	slog.Debug("no loadpoint matched", "charger", cfgName)
	return resolved{cfgName: cfgName, charger: match}, 0, nil
}

func (d Deps) status(w http.ResponseWriter, r *http.Request) {
	rs, code, err := d.resolveCharger(r)
	if err != nil {
		utils.WriteErr(w, code, err)
		return
	}

	out := StatusData{Charger: rs.cfgName}
	if rs.hasLp {
		lp := rs.lp
		out.Mode = lp.Mode
		out.Connected = lp.Connected
		out.Charging = lp.Charging
		out.Enabled = lp.Enabled
		out.MaxCurrent = lp.EffectiveMaxCurrent
		if out.MaxCurrent == 0 {
			out.MaxCurrent = lp.MaxCurrent
		}
		out.ChargePower = lp.ChargePower
		out.Phases = lp.PhasesActive
		out.Car = d.lookupCar(lp)
		out.State = stateLetter(lp)
	}

	if out.State == "" {
		if st, cerr := rs.charger.Status(r.Context()); cerr == nil && st.State != "" {
			out.State = st.State
		}
	}
	utils.WriteOK(w, out)
}

func (d Deps) enabled(w http.ResponseWriter, r *http.Request) {
	rs, code, err := d.resolveCharger(r)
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
	rs, code, rerr := d.resolveCharger(r)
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

func (d Deps) lookupCar(lp evcc.LoadpointState) CarInfo {
	info := CarInfo{
		ID:    lp.VehicleID,
		Title: lp.VehicleTitle,
		Soc:   int(lp.VehicleSoc),
		Range: int(lp.VehicleRange),
	}
	if lp.VehicleID == "" {
		return info
	}
	cfg := d.Cfg.Get()
	if cfg == nil {
		return info
	}
	if u := cfg.FindUserByCar(lp.VehicleID); u != nil {
		info.User = u.Name
	}
	return info
}

// stateLetter maps an evcc loadpoint to an IEC 61851 letter for evcc-compatible
// custom-charger consumers. evcc itself doesn't expose iec61851_state on the
// loadpoint, so this is a coarse approximation derived from connected/charging.
func stateLetter(lp evcc.LoadpointState) string {
	switch {
	case lp.Charging:
		return "C"
	case lp.Connected:
		return "B"
	default:
		return "A"
	}
}
