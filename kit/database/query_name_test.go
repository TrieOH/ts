package database

import "testing"

func TestQueryName(t *testing.T) {
	tests := map[string]struct{ sql, want string }{
		"sqlc query":        {"-- name: GetUserByID :one\nSELECT id FROM users WHERE id = $1\n", "GetUserByID"},
		"no name":           {"\n\t\tselect 1", "SELECT"},
		"transaction":       {"begin", "BEGIN"},
		"ordinary comment":  {"-- name: the user\nSELECT 1", "SELECT"},
		"comment not first": {"SELECT 1 -- name: GetUserByID :one", "SELECT"},
	}
	for name, tt := range tests {
		t.Run(name, func(t *testing.T) {
			got := queryName(t.Context(), tt.sql)
			if got != tt.want {
				t.Errorf("queryName() = %q, want %q", got, tt.want)
			}
		})
	}
}

// TestSeenQueriesOf — a query is named from the text Postgres's statistics
// keep: no comment, and values replaced with placeholders.
func TestSeenQueriesOf(t *testing.T) {
	var q queryNames
	sql := "-- name: ListOpen :many\nSELECT id FROM t\nWHERE state = 'open' AND owner = $1\nLIMIT 10;\n"
	name, body, ok := cutSQLCName(sql)
	if !ok {
		t.Fatal("no sqlc name found")
	}
	q.add(name, sql, body)

	if got := q.of("SELECT id FROM t\nWHERE state = $2 AND owner = $1\nLIMIT $3"); got != "ListOpen" {
		t.Errorf("of() = %q, want ListOpen", got)
	}
	if got := q.of("SELECT id FROM other LIMIT $1"); got != "" {
		t.Errorf("of() = %q for a query never run, want none", got)
	}
}
