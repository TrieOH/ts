package database

import (
	"context"
	"encoding"
	"encoding/json"
	"errors"
	"fmt"
	"reflect"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgtype"
	"github.com/jackc/pgx/v5/pgxpool"
)

// BatchOnce runs b in one round trip. pgx's SendBatch takes two when its
// queries are new to the connection: it prepares them, then runs them. That
// pays off for queries that repeat; use this for ones a connection runs once,
// like what a Backend loads at boot. Postgres runs the batch as one
// transaction, and the callbacks set on the queued queries read the results.
//
// Arguments travel as text and Postgres infers their types, so a parameter
// whose type the SQL doesn't fix needs a cast ($1::text).
func BatchOnce(ctx context.Context, pool *pgxpool.Pool, b *pgx.Batch) error {
	conn, err := pool.Acquire(ctx)
	if err != nil {
		return err
	}
	defer conn.Release()

	types := conn.Conn().TypeMap()
	var raw pgconn.Batch
	for _, q := range b.QueuedQueries {
		args := make([][]byte, len(q.Arguments))
		for i, arg := range q.Arguments {
			args[i], err = textArg(types, arg)
			if err != nil {
				return fmt.Errorf("batch argument $%d: %w", i+1, err)
			}
		}
		raw.ExecParams(q.SQL, args, nil, nil, []int16{pgtype.BinaryFormatCode})
	}

	results := conn.Conn().PgConn().ExecBatch(ctx, &raw)
	read := &onceResults{types: types, results: results}
	for _, q := range b.QueuedQueries {
		if q.Fn == nil {
			_, err = read.Exec()
		} else {
			err = q.Fn(read)
		}
		if err != nil {
			break
		}
	}
	return errors.Join(err, results.Close())
}

// textArg is arg in Postgres's text format, nil for NULL.
func textArg(types *pgtype.Map, arg any) ([]byte, error) {
	if v := reflect.ValueOf(arg); !v.IsValid() || v.Kind() == reflect.Pointer && v.IsNil() {
		return nil, nil
	}
	switch v := arg.(type) {
	case string:
		return []byte(v), nil
	case json.RawMessage:
		return v, nil
	}
	if t, ok := types.TypeForValue(arg); ok {
		return types.Encode(t.OID, pgtype.TextFormatCode, arg, []byte{})
	}
	if v, ok := arg.(encoding.TextMarshaler); ok {
		return v.MarshalText()
	}
	// A model's enum: a string by another name.
	if v := reflect.Indirect(reflect.ValueOf(arg)); v.Kind() == reflect.String {
		return []byte(v.String()), nil
	}
	return nil, fmt.Errorf("can't send a %T", arg)
}

// onceResults gives the queued queries' callbacks their results, in order.
type onceResults struct {
	types   *pgtype.Map
	results *pgconn.MultiResultReader
}

var errNoResult = errors.New("the batch ended before this query's result")

func (r *onceResults) next() (*pgconn.ResultReader, error) {
	if r.results.NextResult() {
		return r.results.ResultReader(), nil
	}
	err := r.results.Close()
	if err == nil {
		err = errNoResult
	}
	return nil, err
}

func (r *onceResults) Exec() (pgconn.CommandTag, error) {
	res, err := r.next()
	if err != nil {
		return pgconn.CommandTag{}, err
	}
	return res.Close()
}

func (r *onceResults) Query() (pgx.Rows, error) { //nolint:ireturn // pgx.BatchResults
	res, err := r.next()
	if err != nil {
		return failedRows{err: err}, err
	}
	return pgx.RowsFromResultReader(r.types, res), nil
}

func (r *onceResults) QueryRow() pgx.Row { //nolint:ireturn // pgx.BatchResults
	rows, _ := r.Query()
	return firstRow{rows}
}

func (r *onceResults) Close() error { return r.results.Close() }

// Tx is nil: the batch began no transaction of its own.
func (r *onceResults) Tx() pgx.Tx { return nil } //nolint:ireturn // pgx.BatchResults

type firstRow struct{ rows pgx.Rows }

func (r firstRow) Scan(dest ...any) error {
	defer r.rows.Close()
	if !r.rows.Next() {
		err := r.rows.Err()
		if err == nil {
			err = pgx.ErrNoRows
		}
		return err
	}
	err := r.rows.Scan(dest...)
	r.rows.Close()
	return errors.Join(err, r.rows.Err())
}

// failedRows is the rows of a query that has none to read. A reader stops at
// Next and finds the error in Err.
type failedRows struct {
	pgx.Rows

	err error
}

func (r failedRows) Close()            {}
func (r failedRows) Err() error        { return r.err }
func (r failedRows) Next() bool        { return false }
func (r failedRows) Scan(...any) error { return r.err }
func (r failedRows) CommandTag() pgconn.CommandTag {
	return pgconn.CommandTag{}
}
