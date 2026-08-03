package routes

import (
	"bytes"
	"embed"
	"fmt"
	"io/fs"
	"log/slog"
	"net/http"
	"sort"
	"strconv"
	"time"

	"github.com/HappyTobi/evcc-cos/server/evcc"
	"github.com/HappyTobi/evcc-cos/server/invoices"
	"github.com/HappyTobi/evcc-cos/server/logbuffer"
	"github.com/HappyTobi/evcc-cos/server/powerhistory"
	"github.com/HappyTobi/evcc-cos/server/utils"
	"github.com/HappyTobi/evcc-cos/server/version"
)

//go:embed webui
var webFS embed.FS

// registerWeb wires the status web page and its backing JSON endpoints.
//
//	GET /                 dashboard (HTML)
//	GET /assets/<file>    embedded static assets (e.g. the e-tron SVG)
//	GET /api/web/overview aggregated charger + vehicle + build status
//	GET /api/web/logs     recent in-memory log entries
//	GET /api/web/power    rolling charge-power history (last hour)
//	GET /api/web/invoices persisted monthly invoices
//	POST /api/web/invoices/check reconcile missing invoices now
func (d Deps) registerWeb(mux *http.ServeMux) {
	assets, err := fs.Sub(webFS, "webui")
	if err != nil {
		// Embedding is compile-time; this can only fail if the directory is
		// renamed without updating the embed directive.
		panic("routes: webui assets unavailable: " + err.Error())
	}

	mux.HandleFunc("GET /{$}", func(w http.ResponseWriter, r *http.Request) {
		serveAsset(w, r, assets, "index.html", "text/html; charset=utf-8")
	})
	mux.HandleFunc("GET /assets/{file}", func(w http.ResponseWriter, r *http.Request) {
		serveAsset(w, r, assets, r.PathValue("file"), "")
	})
	mux.HandleFunc("GET /api/web/overview", d.webOverview)
	mux.HandleFunc("GET /api/web/logs", d.webLogs)
	mux.HandleFunc("GET /api/web/power", d.webPower)
	mux.HandleFunc("GET /api/web/invoices", d.webInvoices)
	mux.HandleFunc("POST /api/web/invoices/check", d.webInvoiceCheck)
	mux.HandleFunc("GET /api/web/invoices/{year}/{month}/{charger}", d.webInvoice)
}

func serveAsset(w http.ResponseWriter, r *http.Request, assets fs.FS, name, contentType string) {
	data, err := fs.ReadFile(assets, name)
	if err != nil {
		http.NotFound(w, r)
		return
	}
	if contentType != "" {
		w.Header().Set("Content-Type", contentType)
	}
	http.ServeContent(w, r, name, time.Time{}, bytes.NewReader(data))
}

// WebOverview is the payload of GET /api/web/overview.
type WebOverview struct {
	Version  version.Info     `json:"version"`
	Evcc     EvccSummary      `json:"evcc"`
	Chargers []ChargerSummary `json:"chargers"`
	Time     time.Time        `json:"time"`
}

// EvccSummary describes connectivity to the upstream evcc instance.
type EvccSummary struct {
	Reachable  bool   `json:"reachable"`
	Loadpoints int    `json:"loadpoints"`
	BaseURL    string `json:"baseUrl,omitempty"`
	Error      string `json:"error,omitempty"`
}

// ChargerSummary is the per-charger view rendered on the dashboard.
type ChargerSummary struct {
	Name       string       `json:"name"`
	BaseURL    string       `json:"baseUrl,omitempty"`
	Online     bool         `json:"online"`
	Error      string       `json:"error,omitempty"`
	State      string       `json:"state,omitempty"`
	Enabled    bool         `json:"enabled"`
	MaxCurrent int          `json:"maxCurrent"`
	Vehicle    *VehicleInfo `json:"vehicle,omitempty"`
	Match      *MatchInfo   `json:"match,omitempty"`
}

func (d Deps) webOverview(w http.ResponseWriter, r *http.Request) {
	ov := WebOverview{Version: version.Get(), Time: time.Now()}

	var baseURL string
	chargerURLs := map[string]string{}
	if d.Cfg != nil {
		if cfg := d.Cfg.Get(); cfg != nil {
			baseURL = cfg.Evcc.BaseURL
			for _, configured := range cfg.Chargers {
				chargerURLs[configured.Name] = configured.BaseURL
			}
		}
	}

	var site evcc.SiteState
	if d.Evcc != nil {
		st, err := d.Evcc.State(r.Context())
		if err != nil {
			ov.Evcc = EvccSummary{Reachable: false, BaseURL: baseURL, Error: err.Error()}
			slog.Debug("web overview: evcc unreachable", "err", err)
		} else {
			site = st
			ov.Evcc = EvccSummary{Reachable: true, Loadpoints: len(st.Loadpoints), BaseURL: baseURL}
		}
	} else {
		ov.Evcc = EvccSummary{BaseURL: baseURL}
	}

	names := make([]string, 0, len(d.Chargers))
	for name := range d.Chargers {
		names = append(names, name)
	}
	sort.Strings(names)

	for _, name := range names {
		c := d.Chargers[name]
		cs := ChargerSummary{Name: name, BaseURL: chargerURLs[name]}
		st, err := c.Status(r.Context())
		if err != nil {
			cs.Online = false
			cs.Error = err.Error()
			slog.Debug("web overview: charger status failed", "charger", name, "err", err)
		} else {
			cs.Online = true
			cs.State = st.State
			cs.Enabled = st.Enabled
			cs.MaxCurrent = st.MaxCurrent
		}
		if ov.Evcc.Reachable {
			lp, found := findLoadpoint(site.Loadpoints, name)
			cs.Vehicle, cs.Match = d.describeMatch(name, lp, found)
		}
		ov.Chargers = append(ov.Chargers, cs)
	}

	utils.WriteOK(w, ov)
}

// WebLogs is the payload of GET /api/web/logs.
type WebLogs struct {
	Entries []logbuffer.Entry `json:"entries"`
}

func (d Deps) webLogs(w http.ResponseWriter, _ *http.Request) {
	entries := []logbuffer.Entry{}
	if d.Logs != nil {
		entries = d.Logs.Entries()
	}
	utils.WriteOK(w, WebLogs{Entries: entries})
}

// WebPower is the payload of GET /api/web/power. WindowSeconds is the
// retention window the samples cover (e.g. 3600 for one hour).
type WebPower struct {
	WindowSeconds int                   `json:"windowSeconds"`
	Samples       []powerhistory.Sample `json:"samples"`
}

func (d Deps) webPower(w http.ResponseWriter, _ *http.Request) {
	out := WebPower{Samples: []powerhistory.Sample{}}
	if d.Power != nil {
		out.WindowSeconds = int(d.Power.Window().Seconds())
		out.Samples = d.Power.Samples()
	}
	utils.WriteOK(w, out)
}

func (d Deps) webInvoices(w http.ResponseWriter, _ *http.Request) {
	items := []invoices.Invoice{}
	if d.Invoices != nil {
		var err error
		items, err = d.Invoices.List()
		if err != nil {
			utils.WriteErr(w, http.StatusInternalServerError, err)
			return
		}
	}
	utils.WriteOK(w, struct {
		Items []invoices.Invoice `json:"items"`
	}{Items: items})
}

func (d Deps) webInvoiceCheck(w http.ResponseWriter, r *http.Request) {
	if d.InvoiceChecker == nil {
		utils.WriteErr(w, http.StatusServiceUnavailable, fmt.Errorf("invoice checker unavailable"))
		return
	}
	checkedAt := time.Now()
	if err := d.InvoiceChecker.Check(r.Context(), checkedAt); err != nil {
		utils.WriteErr(w, http.StatusBadGateway, err)
		return
	}
	utils.WriteOK(w, struct {
		CheckedAt time.Time `json:"checkedAt"`
	}{CheckedAt: checkedAt})
}

func (d Deps) webInvoice(w http.ResponseWriter, r *http.Request) {
	if d.Invoices == nil {
		http.NotFound(w, r)
		return
	}
	year, yearErr := strconv.Atoi(r.PathValue("year"))
	month, monthErr := strconv.Atoi(r.PathValue("month"))
	if yearErr != nil || monthErr != nil {
		http.NotFound(w, r)
		return
	}
	file, err := d.Invoices.Open(year, month, r.PathValue("charger"))
	if err != nil {
		http.NotFound(w, r)
		return
	}
	defer file.Close()
	w.Header().Set("Content-Type", "application/pdf")
	w.Header().Set("Content-Disposition", fmt.Sprintf(`inline; filename="invoice-%02d.pdf"`, month))
	http.ServeContent(w, r, fmt.Sprintf("invoice-%02d.pdf", month), time.Time{}, file)
}
