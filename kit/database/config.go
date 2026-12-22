package database

import (
	"context"
	"fmt"
	"log/slog"
	"net"
	"net/url"
	"time"

	"github.com/TrieOH/ts/kit/telemetry"

	"github.com/jackc/pgx/v5/pgxpool"
	"go.opentelemetry.io/otel/codes"
)

type Config struct {
	Host           string
	Port           string
	DB             string
	User           string
	Password       string
	SSLMode        string
	ChannelBinding string
	// SSLNegotiation is "direct" to start TLS without asking first. Empty is
	// Postgres's own way. It needs an SSLMode that requires TLS.
	SSLNegotiation string
	// SkipPing leaves out the ping after the first connection. The first query
	// then finds out what the ping would have, so the caller retries it.
	SkipPing bool
	// MaxConns caps the pgx pool; zero keeps pgx's default.
	MaxConns int32
}

func (c Config) DSN() string {
	ssl := c.SSLMode
	if ssl == "" {
		ssl = "require"
	}
	channelBinding := c.ChannelBinding
	if channelBinding == "" {
		channelBinding = "require"
	}
	query := url.Values{}
	query.Set("sslmode", ssl)
	query.Set("channel_binding", channelBinding)
	if c.SSLNegotiation == "direct" && ssl != "disable" && ssl != "allow" && ssl != "prefer" {
		query.Set("sslnegotiation", "direct")
	}
	return fmt.Sprintf(
		"postgres://%s@%s/%s?%s",
		url.UserPassword(c.User, c.Password).String(), net.JoinHostPort(c.Host, c.port()), url.PathEscape(c.DB), query.Encode(),
	)
}

func (c Config) port() string {
	if c.Port == "" {
		return "5432"
	}
	return c.Port
}

// SetupDB is Connect followed by CheckConstraints, for a command that runs
// once. A Backend's postgres module runs the check after the boot instead.
func SetupDB(ctx context.Context, cfg Config, constraints ConstraintErrors) (*pgxpool.Pool, error) {
	db, err := Connect(ctx, cfg, constraints)
	if err != nil {
		return nil, err
	}
	CheckConstraints(ctx, db, constraints)
	return db, nil
}

// Connect is the Postgres adapter's boot entry point: it connects to the
// service database and registers the named error of each constraint. It never
// migrates (`just migrate <svc>` owns the schema) and returns errors instead
// of exiting, so the caller's boot path owns process failure. Its span joins
// ctx's trace.
func Connect(ctx context.Context, cfg Config, constraints ConstraintErrors) (*pgxpool.Pool, error) {
	ctx, span := telemetry.StartSpan(ctx, "db.connect")
	defer span.End()
	db, err := WaitForDB(ctx, 30*time.Second, cfg)
	if err != nil {
		span.RecordError(err)
		span.SetStatus(codes.Error, "connect")
		return nil, fmt.Errorf("connect: %w", err)
	}
	UseConstraints(constraints)
	return db, nil
}

// CheckConstraints warns when the registry and the schema drift apart. A gap
// degrades one error to a 500; it must never stop a boot. Each Backend's
// tests fail on drift in either direction before a deploy.
func CheckConstraints(ctx context.Context, db *pgxpool.Pool, constraints ConstraintErrors) {
	ctx, span := telemetry.StartSpan(ctx, "db.constraints")
	defer span.End()
	checkCtx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	missing, unknown, err := RegistryDrift(checkCtx, db, constraints)
	switch {
	case err != nil && ctx.Err() != nil:
		// The process is stopping.
	case err != nil:
		span.RecordError(err)
		span.SetStatus(codes.Error, "constraints")
		telemetry.Log().WarnContext(ctx, "constraint registry check failed", telemetry.Err(err))
	case len(missing) > 0 || len(unknown) > 0:
		span.SetStatus(codes.Error, "constraints")
		telemetry.Log().WarnContext(ctx, "constraint registry drift",
			slog.Any("missing", missing), slog.Any("unknown", unknown))
	}
}
