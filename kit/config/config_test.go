package config

import (
	"testing"

	"github.com/caarlos0/env/v11"
)

// parse runs env parsing against a fixed environment instead of
// os.Environ, so tests exercise the tags exactly as boot would.
func parse(t *testing.T, environ map[string]string, cfg any) {
	t.Helper()
	err := env.ParseWithOptions(cfg, env.Options{Environment: environ})
	if err != nil {
		t.Fatalf("parse: %v", err)
	}
}

func TestPostgresPrefixInjection(t *testing.T) {
	var cfg struct {
		Postgres Postgres `envPrefix:"UNIVENTS_"`
	}
	parse(t, map[string]string{
		"UNIVENTS_POSTGRES_HOST":     "db-host",
		"UNIVENTS_POSTGRES_DB":       "univents",
		"UNIVENTS_POSTGRES_USER":     "univents",
		"UNIVENTS_POSTGRES_PASSWORD": "secret",
	}, &cfg)

	if cfg.Postgres.Host != "db-host" {
		t.Errorf("Host = %q, want db-host", cfg.Postgres.Host)
	}
	if cfg.Postgres.Port != "5432" {
		t.Errorf("Port default = %q, want 5432", cfg.Postgres.Port)
	}
	if cfg.Postgres.SSLMode != "require" || cfg.Postgres.ChannelBinding != "require" {
		t.Errorf("secure connection defaults = sslmode:%q channel_binding:%q", cfg.Postgres.SSLMode, cfg.Postgres.ChannelBinding)
	}
	if cfg.Postgres.DB != "univents" || cfg.Postgres.User != "univents" || cfg.Postgres.Password != "secret" {
		t.Errorf("Postgres fields not parsed: %+v", cfg.Postgres)
	}
}

func TestServerDefaults(t *testing.T) {
	var cfg struct {
		Server
	}
	parse(t, map[string]string{"APP_NAME": "svc", "API_URL": "https://api.example.com"}, &cfg)

	if cfg.Port != "8080" {
		t.Errorf("Port default = %q, want 8080", cfg.Port)
	}
	if cfg.AppName != "svc" {
		t.Errorf("AppName = %q, want svc", cfg.AppName)
	}
	if cfg.DebugMode || cfg.DisableRateLimit {
		t.Errorf("flags should default false: %+v", cfg.Server)
	}
}

func TestDBConfigShapesConnections(t *testing.T) {
	got := DBConnectionConfig(Postgres{
		Host: "h", Port: "5433", DB: "db", User: "u", Password: "p",
		SSLMode: "require", ChannelBinding: "require",
	})

	if got.SSLMode != "require" || got.ChannelBinding != "require" {
		t.Errorf("connection policy drifted: %+v", got)
	}
	if got.Host != "h" || got.Port != "5433" {
		t.Errorf("fields not mapped: %+v", got)
	}
}

func TestSMTPDefaults(t *testing.T) {
	var cfg struct {
		SMTP SMTP
	}
	parse(t, map[string]string{"SMTP_HOST": "mail.example.com", "SMTP_FROM": "noreply@example.com"}, &cfg)

	got := EmailConfig(cfg.SMTP)
	if got.Host != "mail.example.com" || got.From != "noreply@example.com" {
		t.Errorf("SMTP fields not parsed: %+v", got)
	}
	if got.Port != 587 || !got.TLS {
		t.Errorf("defaults = port:%d tls:%v, want 587 and true", got.Port, got.TLS)
	}
}
