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

func TestLoadMissingFile(t *testing.T) {
	if _, err := Load(filepath.Join(t.TempDir(), "nope.yaml")); err == nil {
		t.Fatal("expected error for missing file")
	}
}
