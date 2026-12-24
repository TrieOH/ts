package config

import (
	"strings"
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

func TestClientIPHeader(t *testing.T) {
	for name, tc := range map[string]struct{ value, want string }{
		"blank is the default": {"", "CF-Connecting-IP"},
		"none":                 {"none", "none"},
		"own proxy":            {"X-Real-IP", "X-Real-IP"},
	} {
		t.Run(name, func(t *testing.T) {
			var cfg Server
			parse(t, map[string]string{"APP_NAME": "svc", "API_URL": "https://api.example.com", "CLIENT_IP_HEADER": tc.value}, &cfg)
			if cfg.ClientIPHeader != tc.want {
				t.Errorf("ClientIPHeader = %q, want %q", cfg.ClientIPHeader, tc.want)
			}
		})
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

func TestExplainMissingListsEveryUnsetVariable(t *testing.T) {
	var cfg struct {
		Name    string `env:"APP_NAME,required"`
		URL     string `env:"API_URL,required"`
		Headers string `env:"CORS_ALLOWED_HEADERS,required,notEmpty"`
	}
	err := env.ParseWithOptions(&cfg, env.Options{Environment: map[string]string{"CORS_ALLOWED_HEADERS": ""}})
	if err == nil {
		t.Fatal("want an error")
	}
	var b strings.Builder
	explainMissing(&b, err)
	want := "config: 3 required variables are not set\n  APP_NAME\n  API_URL\n  CORS_ALLOWED_HEADERS\nhint: copy .example.env to .env"
	if !strings.HasPrefix(b.String(), want) {
		t.Errorf("got:\n%s\nwant it to start with:\n%s", b.String(), want)
	}
}

func TestExplainMissingIgnoresOtherErrors(t *testing.T) {
	var cfg struct {
		Port int `env:"PORT"`
	}
	err := env.ParseWithOptions(&cfg, env.Options{Environment: map[string]string{"PORT": "x"}})
	var b strings.Builder
	explainMissing(&b, err)
	if b.Len() != 0 {
		t.Errorf("a parse error isn't a missing variable: %q", b.String())
	}
}

func TestParseFromTreatsBlankEnvAsUnset(t *testing.T) {
	type appConfig struct {
		Server

		Postgres Postgres `envPrefix:"WSPR_"`
		RootKey  string   `env:"WSPR_ROOT_KEY,required"`
		Optional string   `env:"OPTIONAL_VAR"`
	}
	_, err := parseFrom[appConfig]([]string{
		"APP_NAME=WSPR",
		"API_URL=http://localhost:8084",
		"WSPR_POSTGRES_HOST=wspr-db",
		"WSPR_POSTGRES_DB=wspr",
		"WSPR_POSTGRES_USER=wspr",
		"WSPR_POSTGRES_PASSWORD=",
		"WSPR_ROOT_KEY=",
		"OPTIONAL_VAR=",
	})
	if err == nil {
		t.Fatal("want an error for blank required variables")
	}
	var b strings.Builder
	explainMissing(&b, err)
	want := "config: 2 required variables are not set\n  WSPR_POSTGRES_PASSWORD\n  WSPR_ROOT_KEY\n"
	if !strings.HasPrefix(b.String(), want) {
		t.Errorf("got:\n%s\nwant it to start with:\n%s", b.String(), want)
	}
}

func TestSharedBlocksRejectBlankValues(t *testing.T) {
	var cfg struct {
		Server
		CORS
		SMTP

		Postgres Postgres `envPrefix:"WSPR_"`
	}
	err := env.ParseWithOptions(&cfg, env.Options{Environment: map[string]string{
		"APP_NAME":               "",
		"API_URL":                "",
		"WSPR_POSTGRES_HOST":     "",
		"WSPR_POSTGRES_DB":       "",
		"WSPR_POSTGRES_USER":     "",
		"WSPR_POSTGRES_PASSWORD": "",
		"CORS_ALLOWED_ORIGINS":   "",
		"CORS_ALLOWED_HEADERS":   "",
		"SMTP_HOST":              "",
		"SMTP_FROM":              "",
	}})
	if err == nil {
		t.Fatal("want an error for blank shared block fields")
	}
	got := missingVars(err)
	if len(got) != 10 {
		t.Errorf("missingVars = %v (len %d), want all 10", got, len(got))
	}
}
