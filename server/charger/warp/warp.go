// Package warp implements the WARP charger HTTP API.
//
// Mirrors the public API surface used by github.com/HappyTobi/warp:
//
//   - GET  /evse/state                       -> charger state (IEC 61851)
//   - GET  /evse/external_current            -> external current in mA
//   - POST /evse/external_current            -> set external current in mA
//   - GET  /evse/external_clear_on_disconnect
//   - POST /evse/external_clear_on_disconnect
//   - PUT  /evse/stop_charging
//   - PUT  /evse/start_charging
//   - GET  /users/all_usernames              -> packed binary, 32-byte chunks
//   - GET  /nfc/config                       -> authorized_tags
//   - GET  /nfc/seen_tags                    -> recently seen tags
//   - PUT  /nfc/inject_tag_start
//   - PUT  /nfc/inject_tag_stop
//   - PUT  /charge_tracker/pdf               -> native charge-log PDF
//
// Auth: WARP uses HTTP Digest. Credentials are taken from the charger's own
// config (chargers[].user / chargers[].password). We attempt anonymously
// first and retry with Digest credentials on 401.
package warp

import (
	"bytes"
	"context"
	"crypto/md5" // #nosec G501 -- WARP charger requires MD5 digest auth.
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"strings"
	"time"

	"github.com/HappyTobi/evcc-cos/server/charger"
	"github.com/HappyTobi/evcc-cos/server/httpclient"
)

func init() {
	charger.Register("warp", NewWithHTTPClient)
}

// Charger is the WARP implementation of charger.Charger.
type Charger struct {
	name     string
	baseURL  string
	user     string
	password string
	http     *http.Client
}

// New constructs a WARP charger from config.
func New(cfg charger.Config) (charger.Charger, error) {
	return NewWithHTTPClient(cfg, nil)
}

// NewWithHTTPClient constructs a WARP charger using client for all requests.
func NewWithHTTPClient(cfg charger.Config, client *http.Client) (charger.Charger, error) {
	if cfg.BaseURL == "" {
		return nil, fmt.Errorf("warp: baseUrl required")
	}
	if client == nil {
		client = httpclient.New(0, 0)
	}
	return &Charger{
		name:     cfg.Name,
		baseURL:  strings.TrimRight(cfg.BaseURL, "/"),
		user:     cfg.User,
		password: cfg.Password,
		http:     client,
	}, nil
}

// Name returns the configured charger name.
func (c *Charger) Name() string { return c.name }

// Status reads the charger's current state and external current setting.
func (c *Charger) Status(ctx context.Context) (charger.Status, error) {
	state, err := c.getState(ctx)
	if err != nil {
		return charger.Status{}, err
	}
	mA, err := c.readExternalCurrent(ctx)
	if err != nil {
		return charger.Status{}, err
	}
	return charger.Status{
		Enabled:    mA >= 6000,
		MaxCurrent: mA / 1000,
		State:      iecLetter(state),
	}, nil
}

// Enabled returns whether external charging is currently allowed (>= 6 A).
func (c *Charger) Enabled(ctx context.Context) (bool, error) {
	mA, err := c.readExternalCurrent(ctx)
	if err != nil {
		return false, err
	}
	return mA >= 6000, nil
}

// Enable starts (on=true) or stops (on=false) a charging session.
//
// On true: looks up user on the charger, finds their authorized NFC tag,
// injects it, then triggers /evse/start_charging. On false: stops the
// currently active session via inject_tag_stop (or /evse/stop_charging
// fallback). user is required when on=true.
func (c *Charger) Enable(ctx context.Context, on bool, user string) error {
	if !on {
		return c.stop(ctx)
	}
	if user == "" {
		return fmt.Errorf("warp: enable=true requires user")
	}

	enabled, err := c.getClearOnDisconnect(ctx)
	if err != nil {
		return err
	}
	if !enabled {
		if err := c.setClearOnDisconnect(ctx, true); err != nil {
			return err
		}
	}

	uid, err := c.findUserID(ctx, user)
	if err != nil {
		return err
	}
	tag, err := c.findAuthorizedTag(ctx, uid)
	if err != nil {
		return err
	}

	mA, err := c.readExternalCurrent(ctx)
	if err != nil {
		return err
	}
	if err := c.setExternalCurrent(ctx, mA); err != nil {
		return err
	}

	body, _ := json.Marshal(userTagCharge{TagType: tag.Type, ID: tag.ID})
	if _, err := c.do(ctx, http.MethodPut, "/nfc/inject_tag_start", body); err != nil {
		return err
	}

	_, err = c.do(ctx, http.MethodPut, "/evse/start_charging", []byte("{}"))
	return err
}

// MaxCurrent sets the external current (in amperes; converted to mA on the wire).
func (c *Charger) MaxCurrent(ctx context.Context, amps int) error {
	return c.setExternalCurrent(ctx, amps*1000)
}

type chargeTrackerPDFRequest struct {
	APINotFinalAcknowledged bool   `json:"api_not_final_acked"`
	Language                int    `json:"language"`
	StartTimestampMinute    uint32 `json:"start_timestamp_min"`
	EndTimestampMinute      uint32 `json:"end_timestamp_min"`
	UserFilter              int    `json:"user_filter"`
	Letterhead              string `json:"letterhead"`
}

// Invoice asks WARP to generate a PDF from the supplied first through last
// calendar date. Time-of-day values are intentionally discarded.
func (c *Charger) Invoice(ctx context.Context, from, to time.Time) ([]byte, error) {
	from = dateOnly(from)
	to = dateOnly(to)
	startMinute := from.Unix() / 60
	endMinute := to.Unix() / 60
	if startMinute < 0 || endMinute <= startMinute || endMinute > int64(^uint32(0)) {
		return nil, fmt.Errorf("warp: invalid invoice period %s to %s", from, to)
	}
	payload, err := json.Marshal(chargeTrackerPDFRequest{
		APINotFinalAcknowledged: true,
		Language:                1,
		StartTimestampMinute:    uint32(startMinute),
		EndTimestampMinute:      uint32(endMinute),
		UserFilter:              -2,
		Letterhead:              "",
	})
	if err != nil {
		return nil, fmt.Errorf("warp: encode invoice request: %w", err)
	}
	ctx = httpclient.WithAttemptTimeout(ctx, 2*time.Minute)
	pdf, err := c.do(ctx, http.MethodPut, "/charge_tracker/pdf", payload)
	if err != nil {
		return nil, err
	}
	if !bytes.HasPrefix(pdf, []byte("%PDF")) {
		return nil, fmt.Errorf("warp: charge_tracker/pdf returned invalid PDF data")
	}
	return pdf, nil
}

func dateOnly(value time.Time) time.Time {
	return time.Date(value.Year(), value.Month(), value.Day(), 0, 0, 0, 0, value.Location())
}

// --- WARP HTTP helpers ---------------------------------------------------

type externalCurrent struct {
	Current int `json:"current"`
}

type clearOnDisconnect struct {
	Enabled bool `json:"clear_on_disconnect"`
}

type userTag struct {
	UserID int    `json:"user_id"`
	Type   int    `json:"tag_type"`
	ID     string `json:"tag_id"`
}

type authorizedTags struct {
	Tags []userTag `json:"authorized_tags"`
}

type seenTag struct {
	Type     int    `json:"tag_type"`
	ID       string `json:"tag_id"`
	LastSeen int    `json:"last_seen"`
}

type userTagCharge struct {
	TagType int    `json:"tag_type"`
	ID      string `json:"tag_id"`
}

func (c *Charger) getState(ctx context.Context) (map[string]any, error) {
	body, err := c.do(ctx, http.MethodGet, "/evse/state", nil)
	if err != nil {
		return nil, err
	}
	var m map[string]any
	if err := json.Unmarshal(body, &m); err != nil {
		return nil, fmt.Errorf("warp: decode evse/state: %w", err)
	}
	return m, nil
}

func (c *Charger) readExternalCurrent(ctx context.Context) (int, error) {
	body, err := c.do(ctx, http.MethodGet, "/evse/external_current", nil)
	if err != nil {
		return 0, err
	}
	var ec externalCurrent
	if err := json.Unmarshal(body, &ec); err != nil {
		return 0, fmt.Errorf("warp: decode external_current: %w", err)
	}
	return ec.Current, nil
}

func (c *Charger) setExternalCurrent(ctx context.Context, mA int) error {
	body, _ := json.Marshal(externalCurrent{Current: mA})
	_, err := c.do(ctx, http.MethodPost, "/evse/external_current", body)
	return err
}

func (c *Charger) getClearOnDisconnect(ctx context.Context) (bool, error) {
	body, err := c.do(ctx, http.MethodGet, "/evse/external_clear_on_disconnect", nil)
	if err != nil {
		return false, err
	}
	var cd clearOnDisconnect
	if err := json.Unmarshal(body, &cd); err != nil {
		return false, fmt.Errorf("warp: decode clear_on_disconnect: %w", err)
	}
	return cd.Enabled, nil
}

func (c *Charger) setClearOnDisconnect(ctx context.Context, on bool) error {
	body, _ := json.Marshal(clearOnDisconnect{Enabled: on})
	_, err := c.do(ctx, http.MethodPost, "/evse/external_clear_on_disconnect", body)
	return err
}

func (c *Charger) stop(ctx context.Context) error {
	body, err := c.do(ctx, http.MethodGet, "/nfc/seen_tags", nil)
	if err == nil {
		var tags []seenTag
		if jerr := json.Unmarshal(body, &tags); jerr == nil {
			for _, t := range tags {
				if t.ID == "" {
					continue
				}
				payload, _ := json.Marshal(userTagCharge{TagType: t.Type, ID: t.ID})
				_, err := c.do(ctx, http.MethodPut, "/nfc/inject_tag_stop", payload)
				return err
			}
		}
	}
	_, err = c.do(ctx, http.MethodPut, "/evse/stop_charging", []byte("{}"))
	return err
}

func (c *Charger) findAuthorizedTag(ctx context.Context, userID int) (userTag, error) {
	body, err := c.do(ctx, http.MethodGet, "/nfc/config", nil)
	if err != nil {
		return userTag{}, err
	}
	var at authorizedTags
	if err := json.Unmarshal(body, &at); err != nil {
		return userTag{}, fmt.Errorf("warp: decode nfc/config: %w", err)
	}
	for _, t := range at.Tags {
		if t.UserID == userID && t.ID != "" {
			return t, nil
		}
	}
	return userTag{}, fmt.Errorf("warp: no authorized NFC tag for user_id=%d", userID)
}

// findUserID resolves a username to its WARP user_id by parsing the binary
// /users/all_usernames payload (N*32-byte alternating username/display_name
// chunks; user_id = chunk_index/2).
func (c *Charger) findUserID(ctx context.Context, username string) (int, error) {
	body, err := c.do(ctx, http.MethodGet, "/users/all_usernames", nil)
	if err != nil {
		return 0, err
	}
	const chunk = 32
	for i := 0; i+chunk <= len(body); i += chunk * 2 {
		name := strings.TrimRight(string(body[i:i+chunk]), "\x00")
		if name == "" {
			continue
		}
		if strings.EqualFold(name, username) {
			return i / (chunk * 2), nil
		}
	}
	return 0, fmt.Errorf("warp: user %q not found on charger", username)
}

// iecLetter maps the iec61851_state numeric field to its letter.
func iecLetter(state map[string]any) string {
	v, ok := state["iec61851_state"].(float64)
	if !ok {
		return ""
	}
	switch int(v) {
	case 0:
		return "A"
	case 1:
		return "B"
	case 2:
		return "C"
	case 3:
		return "D"
	case 4:
		return "F"
	}
	return ""
}

// --- HTTP transport with optional Digest auth ---------------------------

func (c *Charger) do(ctx context.Context, method, path string, body []byte) ([]byte, error) {
	url := c.baseURL + path
	start := time.Now()
	slog.Debug("warp request", "charger", c.name, "method", method, "path", path, "bodyLen", len(body))
	req, err := buildReq(ctx, method, url, body)
	if err != nil {
		return nil, err
	}
	resp, err := c.http.Do(req)
	if err != nil {
		return nil, fmt.Errorf("warp: %s %s: %w", method, path, err)
	}
	defer resp.Body.Close()

	if resp.StatusCode == http.StatusUnauthorized && c.user != "" {
		slog.Debug("warp 401, retrying with digest auth", "charger", c.name, "path", path)
		hdr := digestAuthorize(url, method, c.user, c.password, resp)
		if hdr == "" {
			return nil, fmt.Errorf("warp: %s %s: 401 without Www-Authenticate", method, path)
		}
		req2, err := buildReq(ctx, method, url, body)
		if err != nil {
			return nil, err
		}
		req2.Header.Set("Authorization", hdr)
		resp2, err := c.http.Do(req2)
		if err != nil {
			return nil, fmt.Errorf("warp: %s %s (auth): %w", method, path, err)
		}
		defer resp2.Body.Close()
		out, rerr := readOK(resp2, method, path)
		slog.Debug("warp response",
			"charger", c.name, "method", method, "path", path,
			"status", resp2.StatusCode, "duration", time.Since(start), "auth", true)
		return out, rerr
	}
	out, rerr := readOK(resp, method, path)
	slog.Debug("warp response",
		"charger", c.name, "method", method, "path", path,
		"status", resp.StatusCode, "duration", time.Since(start))
	return out, rerr
}

func buildReq(ctx context.Context, method, url string, body []byte) (*http.Request, error) {
	var r io.Reader
	if body != nil {
		r = bytes.NewReader(body)
	}
	req, err := http.NewRequestWithContext(ctx, method, url, r)
	if err != nil {
		return nil, fmt.Errorf("warp: build %s %s: %w", method, url, err)
	}
	req.Header.Set("Content-Type", "application/json")
	return req, nil
}

func readOK(resp *http.Response, method, path string) ([]byte, error) {
	body, err := io.ReadAll(resp.Body)
	if err != nil {
		return nil, fmt.Errorf("warp: read %s %s: %w", method, path, err)
	}
	if resp.StatusCode/100 != 2 {
		return nil, fmt.Errorf("warp: %s %s: status %d", method, path, resp.StatusCode)
	}
	return body, nil
}

// digestAuthorize builds the Authorization header value for an HTTP Digest
// challenge. Returns "" if the challenge is missing.
func digestAuthorize(url, method, user, password string, challenge *http.Response) string {
	parts := digestParts(challenge)
	if parts["nonce"] == "" || parts["realm"] == "" {
		return ""
	}
	cnonce := randHex(8)
	nc := "00000001"
	ha1 := md5hex(user + ":" + parts["realm"] + ":" + password)
	ha2 := md5hex(method + ":" + url)
	resp := md5hex(fmt.Sprintf("%s:%s:%s:%s:%s:%s", ha1, parts["nonce"], nc, cnonce, parts["qop"], ha2))
	return fmt.Sprintf(
		`Digest username="%s", realm="%s", nonce="%s", uri="%s", cnonce="%s", nc=%s, qop=%s, response="%s"`,
		user, parts["realm"], parts["nonce"], url, cnonce, nc, parts["qop"], resp,
	)
}

func digestParts(resp *http.Response) map[string]string {
	out := map[string]string{}
	hdr := resp.Header.Get("Www-Authenticate")
	if hdr == "" {
		return out
	}
	for _, part := range strings.Split(hdr, ",") {
		for _, k := range []string{"nonce", "realm", "qop"} {
			if strings.Contains(part, k) {
				if quoted := strings.Split(part, `"`); len(quoted) >= 2 {
					out[k] = quoted[1]
				}
			}
		}
	}
	return out
}

func md5hex(s string) string {
	h := md5.New() // #nosec G401 -- WARP digest auth requires MD5.
	_, _ = h.Write([]byte(s))
	return hex.EncodeToString(h.Sum(nil))
}

func randHex(n int) string {
	b := make([]byte, n)
	_, _ = io.ReadFull(rand.Reader, b)
	return hex.EncodeToString(b)
}
