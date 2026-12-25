package database

import (
	"context"
	"errors"

	"github.com/exaring/otelpgx"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/trace"
)

// Span attributes of a failed query, next to otelpgx's pgx.sql_state.
const (
	attrError      = attribute.Key("db.error")
	attrConstraint = attribute.Key("db.error.constraint")
	attrTable      = attribute.Key("db.error.table")
)

// tracer is otelpgx's, which also says on the span why a query failed.
type tracer struct{ *otelpgx.Tracer }

func newTracer() tracer {
	return tracer{otelpgx.NewTracer(otelpgx.WithSpanNameCtxFunc(queryName))}
}

func (t tracer) TraceQueryEnd(ctx context.Context, conn *pgx.Conn, data pgx.TraceQueryEndData) {
	describeError(ctx, data.Err)
	t.Tracer.TraceQueryEnd(ctx, conn, data)
}

// TracePrepareEnd sees the errors Postgres finds before running a query, like
// a missing table.
func (t tracer) TracePrepareEnd(ctx context.Context, conn *pgx.Conn, data pgx.TracePrepareEndData) {
	describeError(ctx, data.Err)
	t.Tracer.TracePrepareEnd(ctx, conn, data)
}

// TraceBatchQuery describes a failed item on its batch's span: otelpgx starts
// and ends the item's own span in one call.
func (t tracer) TraceBatchQuery(ctx context.Context, conn *pgx.Conn, data pgx.TraceBatchQueryData) {
	describeError(ctx, data.Err)
	t.Tracer.TraceBatchQuery(ctx, conn, data)
}

// describeError adds why a query failed to the span in ctx: names from the
// schema, never the values that caused it.
func describeError(ctx context.Context, err error) {
	span := trace.SpanFromContext(ctx)
	if err == nil || errors.Is(err, pgx.ErrNoRows) || !span.IsRecording() {
		return
	}
	span.SetAttributes(attrError.String(errorKind(err)))
	pgErr, ok := errors.AsType[*pgconn.PgError](err)
	if !ok {
		return
	}
	if pgErr.ConstraintName != "" {
		span.SetAttributes(attrConstraint.String(pgErr.ConstraintName))
	}
	if pgErr.TableName != "" {
		span.SetAttributes(attrTable.String(pgErr.TableName))
	}
}

// errorKinds names the Postgres errors we are likely to meet.
var errorKinds = map[string]string{
	"23502": "missing value",
	"23503": "missing reference",
	"23505": "duplicate",
	"23514": "failed check",
	"23P01": "overlap",
	"40001": "serialization conflict",
	"40P01": "deadlock",
	"42501": "permission denied",
	"42601": "syntax error",
	"42703": "missing column",
	"42P01": "missing table",
	"53100": "disk full",
	"53300": "too many connections",
	"55P03": "lock timeout",
	"57014": "timeout",
	"57P01": "database stopped",
}

func errorKind(err error) string {
	pgErr, ok := errors.AsType[*pgconn.PgError](err)
	switch {
	case ok && errorKinds[pgErr.Code] != "":
		return errorKinds[pgErr.Code]
	case ok:
		return pgErr.Code
	case errors.Is(err, context.DeadlineExceeded):
		return "timeout"
	case errors.Is(err, context.Canceled):
		return "canceled"
	}
	return "connection"
}
