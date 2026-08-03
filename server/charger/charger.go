// Package charger defines the abstraction every charger implementation must
// satisfy and a small registry that maps config "type" values to constructors.
package charger

import (
	"context"
	"fmt"
	"net/http"
	"sync"
	"time"
)

// Status is the runtime view of a charger.
type Status struct {
	Enabled    bool   `json:"enabled"`
	MaxCurrent int    `json:"maxCurrent"`
	State      string `json:"state,omitempty"` // IEC 61851 letter (A..F) when known
}

// Charger is the abstraction every supported charger must implement.
//
// HTTP credentials (when needed) live on the charger itself via Config.User /
// Config.Password and are managed by the implementation; callers don't pass
// them through the interface.
//
// Enable additionally takes a user identity. For chargers with a per-user
// concept (like WARP, which uses NFC tags per user) this selects which
// authorized tag is injected. Empty user means "no user concept".
type Charger interface {
	Name() string
	Status(ctx context.Context) (Status, error)
	Enabled(ctx context.Context) (bool, error)
	Enable(ctx context.Context, on bool, user string) error
	MaxCurrent(ctx context.Context, amps int) error
}

// InvoiceSource is implemented by chargers that generate monthly PDF invoices.
type InvoiceSource interface {
	Invoice(ctx context.Context, from, to time.Time) ([]byte, error)
}

// Config is the per-charger configuration block parsed from config.yaml.
//
// User and Password are optional HTTP credentials used by the charger
// implementation to authenticate against the device.
type Config struct {
	Name     string `yaml:"name"`
	Type     string `yaml:"type"`
	BaseURL  string `yaml:"baseUrl"`
	User     string `yaml:"user,omitempty"`
	Password string `yaml:"password,omitempty"`
}

// Constructor builds a Charger from its config block and shared HTTP client.
type Constructor func(Config, *http.Client) (Charger, error)

var (
	regMu sync.RWMutex
	reg   = map[string]Constructor{}
)

// Register associates a config "type" key with a constructor.
func Register(typeKey string, c Constructor) {
	regMu.Lock()
	defer regMu.Unlock()
	reg[typeKey] = c
}

// Build instantiates a charger from its config using the registry.
func Build(cfg Config, client *http.Client) (Charger, error) {
	regMu.RLock()
	c, ok := reg[cfg.Type]
	regMu.RUnlock()
	if !ok {
		return nil, fmt.Errorf("charger: unknown type %q", cfg.Type)
	}
	return c(cfg, client)
}
