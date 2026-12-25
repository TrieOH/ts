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
