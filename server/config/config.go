// Package config loads and holds the application configuration.
//
// fsnotify-based hot reload is intentionally deferred to a follow-up change.
// The Holder type already supports atomic swap so the reload wiring is a
// non-breaking addition.
package config

import (
	"fmt"
	"os"
	"sync/atomic"

	"github.com/HappyTobi/evcc-cos/server/charger"
	"gopkg.in/yaml.v3"
)

// Config is the root configuration document.
type Config struct {
	Cos      CosConfig        `yaml:"cos"`
	Server   ServerConfig     `yaml:"server"`
	Evcc     EvccConfig       `yaml:"evcc"`
	Chargers []charger.Config `yaml:"chargers"`
	Users    []User           `yaml:"users"`
}

type CosConfig struct {
	Settings SettingsConfig `yaml:"settings"`
}

type SettingsConfig struct {
	Retry         int    `yaml:"retry"`
	Sleep         int    `yaml:"sleep"`
	InvoiceFolder string `yaml:"invoiceFolder"`
}

const (
	DefaultRetry         = 3
	DefaultSleep         = 3
	DefaultInvoiceFolder = "/data/invoices"
)

type ServerConfig struct {
	Addr string `yaml:"addr"`
}

type EvccConfig struct {
	BaseURL string `yaml:"baseUrl"`
}

// User maps an identity (used in the ?user= API query) to the car evcc
// reports for the connected vehicle and the charger that user uses. The
// user name is what gets passed to the charger for per-user actions (e.g.
// WARP NFC tag injection). HTTP credentials for the charger live on the
// charger config itself, not here.
//
// Selector controls which evcc LoadpointState field User.Car is matched
// against: SelectorID (default) compares against vehicleName, SelectorTitle
// compares against vehicleTitle.
type User struct {
	Name     string `yaml:"name"`
	Car      string `yaml:"car"`
	Charger  string `yaml:"charger"`
	Selector string `yaml:"selector,omitempty"`
}

// Allowed values for User.Selector.
const (
	SelectorID    = "id"
	SelectorTitle = "title"
)

// EffectiveSelector returns the selector to use for u, defaulting to
// SelectorID when unset.
func (u *User) EffectiveSelector() string {
	if u == nil || u.Selector == "" {
		return SelectorID
	}
	return u.Selector
}

// Holder atomically holds the active *Config.
type Holder struct {
	v atomic.Pointer[Config]
}

// NewHolder builds a Holder seeded with cfg.
func NewHolder(cfg *Config) *Holder {
	h := &Holder{}
	h.v.Store(cfg)
	return h
}

// Get returns the currently active config.
func (h *Holder) Get() *Config { return h.v.Load() }

// Set atomically replaces the active config.
func (h *Holder) Set(cfg *Config) { h.v.Store(cfg) }

// Load reads and parses a YAML config file.
func Load(path string) (*Config, error) {
	raw, err := os.ReadFile(path)
	if err != nil {
		return nil, fmt.Errorf("config: read %s: %w", path, err)
	}
	cfg := Default()
	if err := yaml.Unmarshal(raw, cfg); err != nil {
		return nil, fmt.Errorf("config: parse %s: %w", path, err)
	}
	return cfg, nil
}

// Default returns a config suitable for boot without a real evcc.
func Default() *Config {
	return &Config{
		Cos: CosConfig{Settings: SettingsConfig{
			Retry:         DefaultRetry,
			Sleep:         DefaultSleep,
			InvoiceFolder: DefaultInvoiceFolder,
		}},
		Server: ServerConfig{Addr: ":8080"},
		Evcc:   EvccConfig{BaseURL: "http://evcc.local:7070"},
	}
}

// Validate returns an error if cfg is missing required fields or references
// chargers that aren't declared.
func Validate(cfg *Config) error {
	if cfg == nil {
		return fmt.Errorf("config: nil")
	}
	if cfg.Server.Addr == "" {
		return fmt.Errorf("config: server.addr required")
	}
	if cfg.Evcc.BaseURL == "" {
		return fmt.Errorf("config: evcc.baseUrl required")
	}
	if cfg.Cos.Settings.Retry < 0 {
		return fmt.Errorf("config: cos.settings.retry must be non-negative")
	}
	if cfg.Cos.Settings.Sleep < 0 {
		return fmt.Errorf("config: cos.settings.sleep must be non-negative")
	}
	if cfg.Cos.Settings.InvoiceFolder == "" {
		return fmt.Errorf("config: cos.settings.invoiceFolder required")
	}
	known := map[string]bool{}
	for _, c := range cfg.Chargers {
		if c.Name == "" {
			return fmt.Errorf("config: chargers[].name required")
		}
		known[c.Name] = true
	}
	for i, u := range cfg.Users {
		if u.Name == "" {
			return fmt.Errorf("config: users[%d].name required", i)
		}
		if u.Charger != "" && !known[u.Charger] {
			return fmt.Errorf("config: users[%d].charger %q not declared in chargers", i, u.Charger)
		}
		switch u.Selector {
		case "", SelectorID, SelectorTitle:
		default:
			return fmt.Errorf("config: users[%d].selector %q must be %q or %q",
				i, u.Selector, SelectorID, SelectorTitle)
		}
	}
	return nil
}

// FindUser returns the user entry for name (case-insensitive). Returns nil if
// not found.
func (c *Config) FindUser(name string) *User {
	if c == nil {
		return nil
	}
	for i := range c.Users {
		if eqFold(c.Users[i].Name, name) {
			return &c.Users[i]
		}
	}
	return nil
}

// FindUserByCar returns the user that owns the given evcc vehicle id.
// It only considers users whose selector resolves to SelectorID.
func (c *Config) FindUserByCar(carID string) *User {
	if c == nil || carID == "" {
		return nil
	}
	for i := range c.Users {
		u := &c.Users[i]
		if u.EffectiveSelector() != SelectorID {
			continue
		}
		if eqFold(u.Car, carID) {
			return u
		}
	}
	return nil
}

// FindUserByVehicle returns the user matching the given evcc loadpoint
// vehicle fields. Each user is compared using its EffectiveSelector:
// SelectorID matches against vehicleName, SelectorTitle against vehicleTitle.
func (c *Config) FindUserByVehicle(vehicleName, vehicleTitle string) *User {
	if c == nil {
		return nil
	}
	for i := range c.Users {
		u := &c.Users[i]
		var candidate string
		switch u.EffectiveSelector() {
		case SelectorTitle:
			candidate = vehicleTitle
		default:
			candidate = vehicleName
		}
		if candidate == "" {
			continue
		}
		if eqFold(u.Car, candidate) {
			return u
		}
	}
	return nil
}

func eqFold(a, b string) bool {
	if len(a) != len(b) {
		return false
	}
	for i := 0; i < len(a); i++ {
		ca, cb := a[i], b[i]
		if ca >= 'A' && ca <= 'Z' {
			ca += 'a' - 'A'
		}
		if cb >= 'A' && cb <= 'Z' {
			cb += 'a' - 'A'
		}
		if ca != cb {
			return false
		}
	}
	return true
}
