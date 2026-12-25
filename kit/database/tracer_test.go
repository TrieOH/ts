package database

import (
	"context"
	"errors"
	"fmt"
	"testing"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"go.opentelemetry.io/otel/attribute"
	sdktrace "go.opentelemetry.io/otel/sdk/trace"
	"go.opentelemetry.io/otel/sdk/trace/tracetest"
)

func TestDescribeError(t *testing.T) {
	tests := map[string]struct {
		err  error
		want map[attribute.Key]string
	}{
		"constraint": {
			&pgconn.PgError{Code: "23505", ConstraintName: "users_email_key", TableName: "users", Detail: "Key (email)=(a@b.c) already exists."},
			map[attribute.Key]string{attrError: "duplicate", attrConstraint: "users_email_key", attrTable: "users"},
		},
		"unknown code": {&pgconn.PgError{Code: "XX000"}, map[attribute.Key]string{attrError: "XX000"}},
		"timeout":      {fmt.Errorf("query: %w", context.DeadlineExceeded), map[attribute.Key]string{attrError: "timeout"}},
		"canceled":     {context.Canceled, map[attribute.Key]string{attrError: "canceled"}},
		"connection":   {errors.New("broken pipe"), map[attribute.Key]string{attrError: "connection"}},
		"no rows":      {pgx.ErrNoRows, nil},
		"no error":     {nil, nil},
	}
	for name, tt := range tests {
		t.Run(name, func(t *testing.T) {
			spans := tracetest.NewSpanRecorder()
			ctx, span := sdktrace.NewTracerProvider(sdktrace.WithSpanProcessor(spans)).Tracer("test").Start(t.Context(), "query")
			describeError(ctx, tt.err)
			span.End()

			got := spans.Ended()[0].Attributes()
			if len(got) != len(tt.want) {
				t.Fatalf("attributes = %v, want %v", got, tt.want)
			}
			for _, a := range got {
				if tt.want[a.Key] != a.Value.AsString() {
					t.Errorf("%s = %q, want %q", a.Key, a.Value.AsString(), tt.want[a.Key])
				}
			}
		})
	}
}
