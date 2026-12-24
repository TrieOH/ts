package database

import (
	"errors"
	"strings"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
)

// The database errors every Backend shares (ADR-0016). NamedError
// joins them under the Backend's named errors, so callers can match either
// the specific error or its class.
var (
	ErrNotFound            = errors.New("not found")
	ErrUniqueViolation     = errors.New("conflicts with an existing record")
	ErrForeignKeyViolation = errors.New("references a record that does not exist")
	ErrCheckViolation      = errors.New("invalid value")
	ErrExclusionViolation  = errors.New("conflicts with an existing record")
)

// ConstraintError is a violation of a constraint the registry has no named
// error for. It matches its class (errors.Is) and keeps the driver error for
// logs; its constraint name and the driver text never reach a client.
type ConstraintError struct {
	Class      error
	Constraint string
	Err        *pgconn.PgError
}

func (e *ConstraintError) Error() string {
	return e.Class.Error() + " (" + e.Constraint + ")"
}

func (e *ConstraintError) Unwrap() []error { return []error{e.Class, e.Err} }

// NotFoundError is a missing row: it reads as the resource's not-found
// error and matches both it and ErrNotFound (errors.Is).
type NotFoundError struct{ Named error }

func (e *NotFoundError) Error() string { return e.Named.Error() }

func (e *NotFoundError) Unwrap() []error { return []error{e.Named, ErrNotFound} }

// ViolationError is a registered constraint's violation: it reads as the named
// error and matches both it and its class (errors.Is), keeping the driver
// error for logs.
type ViolationError struct {
	Named error
	Class error
	Err   *pgconn.PgError
}

func (e *ViolationError) Error() string { return e.Named.Error() }

func (e *ViolationError) Unwrap() []error { return []error{e.Named, e.Class, e.Err} }

// NamedError is a query's error as the Backend's named one (ADR-0016), or
// nil. notFound is what no row means. constraints are the names this query
// gives a violation, ahead of the registry's.
//
//   - pgx.ErrNoRows: a NotFoundError (the not-found error and ErrNotFound).
//   - A named constraint: a ViolationError (its named error and class).
//   - Any other constraint: a ConstraintError of its class.
//   - Anything else: returned as is (an internal error).
//
// The DB that ts sqlc-plugin generates calls it for every query.
func NamedError(err, notFound error, constraints ...ConstraintErrors) error {
	if err == nil {
		return nil
	}
	if errors.Is(err, pgx.ErrNoRows) {
		return &NotFoundError{Named: notFound}
	}
	pgErr, ok := errors.AsType[*pgconn.PgError](err)
	if !ok {
		return err
	}
	if pgErr.Code == "42P01" || pgErr.Code == "42703" {
		// Still an internal error (a 500); the hint is for the log.
		return &SchemaError{Err: err}
	}
	class := constraintClass(pgErr.Code)
	if class == nil {
		return err
	}
	for _, names := range append(constraints, constraintRegistry) {
		if named, ok := names[pgErr.ConstraintName]; ok {
			return &ViolationError{Named: named, Class: class, Err: pgErr}
		}
	}
	return &ConstraintError{Class: class, Constraint: pgErr.ConstraintName, Err: pgErr}
}

// NoneAffected is NamedError for a write that has to touch a row: n is how
// many it did, and none is notFound.
func NoneAffected(n int64, err, notFound error, constraints ...ConstraintErrors) error {
	if err == nil && n == 0 {
		err = pgx.ErrNoRows
	}
	return NamedError(err, notFound, constraints...)
}

// ErrorHandler is NamedError bound to one resource's not-found error, for a
// hand-written repo. notFound, when given, replaces it for one call.
type ErrorHandler func(err error, notFound ...error) error

// NewErrorHandler builds the handler for one resource.
func NewErrorHandler(notFound error) ErrorHandler {
	return func(err error, override ...error) error {
		if len(override) > 0 {
			return NamedError(err, override[0])
		}
		return NamedError(err, notFound)
	}
}

// SchemaError is a query on a table or column the database doesn't have:
// undefined_table (42P01) or undefined_column (42703), most often a
// migration not applied yet. It answers 500 like any internal error; its
// message carries the hint into the log.
type SchemaError struct{ Err error }

func (e *SchemaError) Error() string {
	return e.Err.Error() + " (pending migrations? run just migrate <backend>)"
}

func (e *SchemaError) Unwrap() error { return e.Err }

func constraintClass(code string) error {
	switch code {
	case "23505":
		return ErrUniqueViolation
	case "23503":
		return ErrForeignKeyViolation
	case "23514":
		return ErrCheckViolation
	case "23P01":
		return ErrExclusionViolation
	}
	return nil
}

// BatchError is a batch with failed items, each named by its id.
type BatchError struct{ Items []BatchItemError }

// BatchItemError is one failed item of a batch.
type BatchItemError struct {
	ID  string
	Err error
}

func (e *BatchError) Error() string {
	msgs := make([]string, len(e.Items))
	for i, item := range e.Items {
		msgs[i] = item.ID + ": " + item.Err.Error()
	}
	return strings.Join(msgs, "; ")
}

func (e *BatchError) Unwrap() []error {
	errs := make([]error, len(e.Items))
	for i, item := range e.Items {
		errs[i] = item.Err
	}
	return errs
}

// BatchExec runs a batch and collects every failed item, mapped by
// named, into one BatchError (nil when all items succeed).
func BatchExec(br interface {
	Exec(func(int, error))
	Close() error
}, named func(error) error, getID func(int) string) error {
	defer func() {
		_ = br.Close()
	}()
	var items []BatchItemError
	br.Exec(func(i int, err error) {
		if err != nil {
			items = append(items, BatchItemError{ID: getID(i), Err: named(err)})
		}
	})
	if len(items) == 0 {
		return nil
	}
	return &BatchError{Items: items}
}
