package config

import (
	"os"
	"path/filepath"
	"testing"
)

func TestLoadParsesYAML(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "config.yaml")
	body := []byte(`
cos:
  settings:
    retry: 5
    sleep: 7
server:
  addr: ":9090"
evcc:
  baseUrl: "http://192.168.0.1:7070"
chargers:
  - name: warp1
    type: warp
    baseUrl: "http://warp.local"
    user: admin
    password: secret
users:
  - name: tobi
    car: Audi
    charger: warp1
`)
	if err := os.WriteFile(path, body, 0o600); err != nil {
		t.Fatal(err)
	}

	cfg, err := Load(path)
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	if cfg.Server.Addr != ":9090" {
		t.Errorf("addr = %q", cfg.Server.Addr)
	}
	if cfg.Cos.Settings.Retry != 5 || cfg.Cos.Settings.Sleep != 7 {
		t.Errorf("cos.settings = %+v", cfg.Cos.Settings)
	}
	if cfg.Evcc.BaseURL != "http://192.168.0.1:7070" {
		t.Errorf("evcc.baseUrl = %q", cfg.Evcc.BaseURL)
	}
	if len(cfg.Chargers) != 1 {
		t.Fatalf("chargers = %+v", cfg.Chargers)
	}
	c := cfg.Chargers[0]
	if c.Type != "warp" || c.User != "admin" || c.Password != "secret" {
		t.Errorf("charger = %+v", c)
	}
	if len(cfg.Users) != 1 {
		t.Fatalf("users = %+v", cfg.Users)
	}
	u := cfg.Users[0]
	if u.Name != "tobi" || u.Car != "Audi" || u.Charger != "warp1" {
		t.Errorf("user = %+v", u)
	}
	if err := Validate(cfg); err != nil {
		t.Fatalf("Validate: %v", err)
	}
}

func TestLoadUsesHTTPSettingsDefaultsWhenOmitted(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "config.yaml")
	body := []byte(`
server:
  addr: ":9090"
evcc:
  baseUrl: "http://evcc.local:7070"
cos:
  settings:
    retry: 4
`)
	if err := os.WriteFile(path, body, 0o600); err != nil {
		t.Fatal(err)
	}

	cfg, err := Load(path)
	if err != nil {
		t.Fatal(err)
	}
	if cfg.Cos.Settings.Retry != 4 {
		t.Errorf("retry = %d, want 4", cfg.Cos.Settings.Retry)
	}
	if cfg.Cos.Settings.Sleep != DefaultSleep {
		t.Errorf("sleep = %d, want default %d", cfg.Cos.Settings.Sleep, DefaultSleep)
	}
	if cfg.Cos.Settings.InvoiceFolder != DefaultInvoiceFolder {
		t.Errorf("invoiceFolder = %q, want default %q", cfg.Cos.Settings.InvoiceFolder, DefaultInvoiceFolder)
	}

	cfg = Default()
	if cfg.Cos.Settings.Retry != DefaultRetry || cfg.Cos.Settings.Sleep != DefaultSleep {
		t.Errorf("default cos.settings = %+v", cfg.Cos.Settings)
	}
}

func TestValidateRejectsNegativeHTTPSettings(t *testing.T) {
	for _, tc := range []struct {
		name     string
		settings SettingsConfig
	}{
		{name: "retry", settings: SettingsConfig{Retry: -1}},
		{name: "sleep", settings: SettingsConfig{Sleep: -1}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			cfg := Default()
			cfg.Cos.Settings = tc.settings
			if err := Validate(cfg); err == nil {
				t.Fatal("expected validation error")
			}
		})
	}
}

func TestValidateRejectsUnknownCharger(t *testing.T) {
	cfg := Default()
	cfg.Users = []User{{Name: "tobi", Car: "Audi", Charger: "ghost"}}
	if err := Validate(cfg); err == nil {
		t.Fatal("expected error for unknown charger reference")
	}
}

func TestFindUserAndByCar(t *testing.T) {
	cfg := &Config{Users: []User{
		{Name: "Tobi", Car: "Audi"},
		{Name: "alex", Car: "tesla"},
	}}
	if u := cfg.FindUser("tobi"); u == nil || u.Name != "Tobi" {
		t.Errorf("FindUser case-insensitive failed: %+v", u)
	}
	if u := cfg.FindUserByCar("Audi"); u == nil || u.Name != "Tobi" {
		t.Errorf("FindUserByCar failed: %+v", u)
	}
	if u := cfg.FindUser("nope"); u != nil {
		t.Errorf("expected nil for unknown user: %+v", u)
	}
}

func TestFindUserByVehicleSelector(t *testing.T) {
	cfg := &Config{Users: []User{
		{Name: "Tobi", Car: "etron"},                            // default → id
		{Name: "alex", Car: "Tesla Model Y", Selector: "title"}, // title selector
		{Name: "sam", Car: "id3", Selector: SelectorID},         // explicit id
	}}
	if u := cfg.FindUserByVehicle("etron", "Audi Q6"); u == nil || u.Name != "Tobi" {
		t.Errorf("default id selector: %+v", u)
	}
	if u := cfg.FindUserByVehicle("vin123", "Tesla Model Y"); u == nil || u.Name != "alex" {
		t.Errorf("title selector: %+v", u)
	}
	if u := cfg.FindUserByVehicle("id3", "VW ID.3"); u == nil || u.Name != "sam" {
		t.Errorf("explicit id selector: %+v", u)
	}
	// Title-selector user must not match by id, even if values collide.
	if u := cfg.FindUserByVehicle("Tesla Model Y", ""); u != nil {
		t.Errorf("title-selector user matched by id: %+v", u)
	}
	// FindUserByCar must skip title-selector users.
	if u := cfg.FindUserByCar("Tesla Model Y"); u != nil {
		t.Errorf("FindUserByCar matched title-selector user: %+v", u)
	}
}

func TestValidateRejectsUnknownSelector(t *testing.T) {
	cfg := Default()
	cfg.Users = []User{{Name: "tobi", Car: "Audi", Selector: "vin"}}
	if err := Validate(cfg); err == nil {
		t.Fatal("expected error for unknown selector")
	}
}

func TestLoadMissingFile(t *testing.T) {
	if _, err := Load(filepath.Join(t.TempDir(), "nope.yaml")); err == nil {
		t.Fatal("expected error for missing file")
	}
}
