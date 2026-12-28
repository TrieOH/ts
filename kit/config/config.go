// Package config holds the env blocks the Backends share: the server
// settings, its own Postgres database, CORS, SMTP and background jobs; the
// IdentityX block lives with its module (lib/backend/identityx). Embed the
// blocks into the backend's Config; the own-DB block takes its service env
// prefix from the envPrefix tag, e.g. INFORMD_POSTGRES_HOST. Genuinely
// per-backend settings (feature fields, providers) stay in the backend's
// config.go, and cmd/main reads the whole Config with Load.
package config

import (
	"fmt"
	"io"
	"os"
	"strings"

	"github.com/TrieOH/ts/kit/database"
	"github.com/TrieOH/ts/kit/email"
	"github.com/TrieOH/ts/kit/errx"

	"github.com/caarlos0/env/v11"
)

// Server is the process-level block, unprefixed in every backend: PORT,
// APP_NAME, API_URL, DEBUG_MODE, PROFILE_PORT, and the rate limit knobs.
type Server struct {
	Port    string `env:"PORT"                       envDefault:"8080"`
	AppName string `env:"APP_NAME,required,notEmpty"`
	// APIURL is the backend's own public base URL; problem type URIs are
	// {APIURL}/problems/{slug}.
	APIURL           string  `env:"API_URL,required,notEmpty"`
	DebugMode        bool    `env:"DEBUG_MODE"`
	DisableRateLimit bool    `env:"DISABLE_RATE_LIMIT"`
	RateLimitRPS     float64 `env:"RATE_LIMIT_RPS"            envDefault:"400"`
	RateLimitBurst   int     `env:"RATE_LIMIT_BURST"          envDefault:"20"`
	// The limit on all of one project's users together, when its server names
	// them with an API key (X-Client-IP-Key).
	RateLimitProjectRPS   float64 `env:"RATE_LIMIT_PROJECT_RPS"   envDefault:"1000"`
	RateLimitProjectBurst int     `env:"RATE_LIMIT_PROJECT_BURST" envDefault:"200"`
	// ProfilePort serves pprof when set; empty leaves it off.
	ProfilePort string `env:"PROFILE_PORT"`
	// ClientIPHeader is the header that names the client's IP. The default
	// is safe only behind Cloudflare, which overwrites it on every request.
	// Behind another proxy, name the header that proxy sets to a single IP.
	// With no proxy, set it to none: otherwise clients choose their own IP.
	// Blank means the default, not none.
	ClientIPHeader string `env:"CLIENT_IP_HEADER" envDefault:"CF-Connecting-IP"`
}

// Postgres is the backend's own database, configured by POSTGRES_* in the
// service's environment.
type Postgres struct {
	Host           string `env:"POSTGRES_HOST,required,notEmpty"`
	Port           string `env:"POSTGRES_PORT"                       envDefault:"5432"`
	DB             string `env:"POSTGRES_DB,required,notEmpty"`
	User           string `env:"POSTGRES_USER,required,notEmpty"`
	Password       string `env:"POSTGRES_PASSWORD,required,notEmpty"`
	SSLMode        string `env:"POSTGRES_SSLMODE"                    envDefault:"require"`
	ChannelBinding string `env:"POSTGRES_CHANNEL_BINDING"            envDefault:"require"`
	// SSLNegotiation "direct" starts TLS right away instead of first asking
	// the server whether it speaks it: one round trip less per connection.
	// Neon and Postgres 17 or newer take it; pgbouncer may not.
	SSLNegotiation string `env:"POSTGRES_SSL_NEGOTIATION" envDefault:"postgres"`
	// MaxConns caps the pool. Zero keeps pgx's default (max(4, NumCPU)).
	// Behind a pooler (Neon's pooled endpoint, pgbouncer) keep it small:
	// every container instance holds its own pool.
	MaxConns int32 `env:"POSTGRES_MAX_CONNS"`
}

// CORS is the CORS pair, unprefixed. Both are comma-separated.
type CORS struct {
	AllowedOrigins string `env:"CORS_ALLOWED_ORIGINS,required,notEmpty"`
	AllowedHeaders string `env:"CORS_ALLOWED_HEADERS,required,notEmpty"`
}

// Jobs is the background jobs block, unprefixed. URL empty runs the jobs
// in-process (local compose); set, they're POSTed to that queue producer,
// which delivers them back to /_jobs (on Cloudflare the Worker sets it).
type Jobs struct {
	URL string `env:"JOBS_URL"`
	// Secret, when set, is required in the Jobs-Secret header of every
	// delivery to /_jobs. The API Worker sends it; nothing else can run a job
	// even if the path were ever reachable from outside.
	Secret string `env:"JOBS_SECRET"`
	// Command makes the process do one thing with its jobs and stop, instead
	// of serving: "run <name> [arg as JSON]", "failed" or "retry <id>". It's
	// what ts jobs uses.
	Command string `env:"JOBS_COMMAND"`
}

// SMTP is the outgoing mail block, unprefixed, for the backends that send
// email: mailpit locally, any SMTP relay when deployed.
type SMTP struct {
	Host     string `env:"SMTP_HOST,required,notEmpty"`
	Port     int    `env:"SMTP_PORT"                   envDefault:"587"`
	Username string `env:"SMTP_USERNAME"`
	Password string `env:"SMTP_PASSWORD"`
	From     string `env:"SMTP_FROM,required,notEmpty"`
	TLS      bool   `env:"SMTP_TLS"                    envDefault:"true"`
	// MonthlyLimit caps the recipients this service mails per calendar
	// month; 0 means no cap (local dev). The services' limits together stay
	// under Cloudflare's included 3,000 a month.
	MonthlyLimit int `env:"SMTP_MONTHLY_LIMIT"`
}

// EmailConfig assembles the SMTP client config from the shared block.
func EmailConfig(s SMTP) email.Config {
	return email.Config{
		Host:     s.Host,
		Port:     s.Port,
		Username: s.Username,
		Password: s.Password,
		From:     s.From,
		TLS:      s.TLS,
	}
}

// DBConnectionConfig assembles the service's database connection settings;
// the schema is migrated outside the API process.
func DBConnectionConfig(p Postgres) database.Config {
	return database.Config{
		Host:           p.Host,
		Port:           p.Port,
		DB:             p.DB,
		User:           p.User,
		Password:       p.Password,
		SSLMode:        p.SSLMode,
		ChannelBinding: p.ChannelBinding,
		SSLNegotiation: p.SSLNegotiation,
		MaxConns:       p.MaxConns,
	}
}

// Load parses a backend's Config from the environment and ends the process
// when that fails: it belongs in cmd/main. Secrets arrive as plain
// environment variables (compose env_file locally, Worker secrets passed
// into the container on Cloudflare). Blank entries like FOO= (as copied from
// .example.env) are treated as unset so every missing required variable is
// reported together on boot.
func Load[T any]() T {
	cfg, err := parseFrom[T](os.Environ())
	if err != nil {
		explainMissing(os.Stderr, err)
	}
	errx.Exit(err, "error loading config")
	return cfg
}

func parseFrom[T any](environ []string) (T, error) {
	var cfg T
	err := env.ParseWithOptions(&cfg, env.Options{Environment: nonEmptyEnviron(environ)})
	return cfg, err
}

func nonEmptyEnviron(environ []string) map[string]string {
	out := make(map[string]string, len(environ))
	for _, entry := range environ {
		k, v, ok := strings.Cut(entry, "=")
		if !ok || v == "" {
			continue
		}
		out[k] = v
	}
	return out
}

// explainMissing writes the required variables err says aren't set as a
// plain block, for a person reading a terminal. The JSON line errx.Exit
// logs after it stays, for log collectors.
func explainMissing(w io.Writer, err error) {
	names := missingVars(err)
	if len(names) == 0 {
		return
	}
	noun := "variables are"
	if len(names) == 1 {
		noun = "variable is"
	}
	var b strings.Builder
	fmt.Fprintf(&b, "config: %d required %s not set\n", len(names), noun)
	for _, n := range names {
		b.WriteString("  " + n + "\n")
	}
	b.WriteString("hint: copy .example.env to .env and fill it in; run it with `just run <svc>`\n")
	_, _ = io.WriteString(w, b.String())
}

// missingVars is the names of the required variables that err (env.Parse's)
// says are unset or empty, in its order.
func missingVars(err error) []string {
	var names []string
	var walk func(error)
	walk = func(e error) {
		switch v := e.(type) { //nolint:errorlint // walks the whole error tree itself, collecting every match
		case env.VarIsNotSetError:
			names = append(names, v.Key)
		case env.EmptyVarError:
			names = append(names, v.Key)
		case interface{ Unwrap() []error }:
			for _, inner := range v.Unwrap() {
				walk(inner)
			}
		case interface{ Unwrap() error }:
			walk(v.Unwrap())
		}
	}
	walk(err)
	return names
}
