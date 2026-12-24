package database_test

import (
	"context"
	"errors"
	"testing"

	"github.com/TrieOH/ts/kit/database"
	"github.com/TrieOH/ts/kit/testdb"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
)

func TestTxDBJoinsTheTransactionInItsContext(t *testing.T) {
	pool := testdb.Postgres(t, "")
	db := database.TxDB(pool)
	_, err := pool.Exec(t.Context(), "CREATE TABLE txdb (n int); ")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _, _ = pool.Exec(context.Background(), "DROP TABLE txdb") })
	count := func(ctx context.Context) (n int) {
		t.Helper()
		err := db.QueryRow(ctx, "SELECT count(*) FROM txdb").Scan(&n)
		if err != nil {
			t.Fatal(err)
		}
		return n
	}

	undo := errors.New("undo")
	err = database.NewPGXTxRunner(pool).WithinTx(t.Context(), func(ctx context.Context) error {
		_, err := db.Exec(ctx, "INSERT INTO txdb VALUES (1)")
		if err != nil {
			return err
		}
		b := &pgx.Batch{}
		b.Queue("INSERT INTO txdb VALUES (2)")
		err = db.SendBatch(ctx, b).Close()
		if err != nil {
			return err
		}
		_, err = db.CopyFrom(ctx, pgx.Identifier{"txdb"}, []string{"n"}, pgx.CopyFromRows([][]any{{3}}))
		if err != nil {
			return err
		}
		rows, err := db.Query(ctx, "SELECT n FROM txdb ORDER BY n")
		if err != nil {
			return err
		}
		seen, err := pgx.CollectRows(rows, pgx.RowTo[int])
		if err != nil {
			return err
		}
		if len(seen) != 3 || count(ctx) != 3 {
			t.Errorf("inside the transaction: %v, want 1, 2 and 3", seen)
		}
		if n := count(database.WithoutTx(ctx)); n != 0 {
			t.Errorf("detached from the transaction: %d rows, want none", n)
		}
		return undo
	})
	if !errors.Is(err, undo) {
		t.Fatal(err)
	}
	if n := count(t.Context()); n != 0 {
		t.Errorf("after the rollback: %d rows, want none", n)
	}
	_, err = db.Exec(t.Context(), "INSERT INTO txdb VALUES (4)")
	if err != nil || count(t.Context()) != 1 {
		t.Errorf("without a transaction the pool didn't take the write: %v", err)
	}
}

func TestNamedError(t *testing.T) {
	missing, taken, registered := errors.New("widget not found"), errors.New("name taken"), errors.New("registered")
	database.UseConstraints(database.ConstraintErrors{"widgets_name_key": registered})
	t.Cleanup(func() { database.UseConstraints(nil) })
	unique := &pgconn.PgError{Code: "23505", ConstraintName: "widgets_name_key"}

	if database.NamedError(nil, missing) != nil {
		t.Error("no error became one")
	}
	err := database.NamedError(pgx.ErrNoRows, missing)
	if !errors.Is(err, missing) || !errors.Is(err, database.ErrNotFound) {
		t.Errorf("no rows: %v", err)
	}
	err = database.NamedError(unique, missing)
	if !errors.Is(err, registered) || !errors.Is(err, database.ErrUniqueViolation) {
		t.Errorf("a registered constraint: %v", err)
	}
	err = database.NamedError(unique, missing, database.ConstraintErrors{"widgets_name_key": taken})
	if !errors.Is(err, taken) || errors.Is(err, registered) {
		t.Errorf("a constraint the query names: %v, want %v", err, taken)
	}
	err = database.NamedError(&pgconn.PgError{Code: "23503", ConstraintName: "other"}, missing, database.ConstraintErrors{"widgets_name_key": taken})
	if _, ok := errors.AsType[*database.ConstraintError](err); !ok || !errors.Is(err, database.ErrForeignKeyViolation) {
		t.Errorf("an unknown constraint: %v", err)
	}
	other := &pgconn.PgError{Code: "57014"}
	err = database.NamedError(other, missing)
	if !errors.Is(err, other) {
		t.Errorf("another error: %v", err)
	}
}

func TestNoneAffected(t *testing.T) {
	missing, failed := errors.New("widget not found"), errors.New("failed")
	err := database.NoneAffected(1, nil, missing)
	if err != nil {
		t.Errorf("one row: %v", err)
	}
	err = database.NoneAffected(0, nil, missing)
	if !errors.Is(err, missing) || !errors.Is(err, database.ErrNotFound) {
		t.Errorf("no row: %v, want %v", err, missing)
	}
	err = database.NoneAffected(0, failed, missing)
	if !errors.Is(err, failed) || errors.Is(err, missing) {
		t.Errorf("a failed query: %v, want %v", err, failed)
	}
}
