package database

import (
	"context"
	"regexp"
	"strings"
	"sync"

	"github.com/exaring/otelpgx"
)

// queryName names a query's span after its sqlc query ("GetUserByID"), so
// traces tell queries apart. A statement without a sqlc name (BEGIN,
// hand-written SQL) keeps its first word, like "SELECT".
//
// Only spans use it. On the duration metric, a name per query would multiply
// the series by the hundreds of queries we have.
func queryName(ctx context.Context, sql string) string {
	name, body, ok := cutSQLCName(sql)
	if !ok {
		return otelpgx.SQLOperationName(ctx, sql)
	}
	seenQueries.add(name, sql, body)
	return name
}

// cutSQLCName splits a sqlc query into the name in its first line
// ("-- name: GetUserByID :one") and the SQL under it.
func cutSQLCName(sql string) (name, body string, ok bool) {
	rest, ok := strings.CutPrefix(strings.TrimSpace(sql), "-- name: ")
	if !ok {
		return "", "", false
	}
	line, body, _ := strings.Cut(rest, "\n")
	fields := strings.Fields(line)
	if len(fields) != 2 || !strings.HasPrefix(fields[1], ":") {
		return "", "", false
	}
	return fields[0], body, true
}

// seenQueries is what this process ran, to name the queries in Postgres's
// statistics: Postgres drops the comment that holds the name.
var seenQueries queryNames

type queryNames struct {
	known  sync.Map // SQL as sent, so a repeated query costs one lookup
	byBody sync.Map // sameQuery(body) to name
}

func (q *queryNames) add(name, sql, body string) {
	if _, seen := q.known.LoadOrStore(sql, true); !seen {
		q.byBody.Store(sameQuery(body), name)
	}
}

// of is the sqlc name of a query as Postgres's statistics show it, or "".
func (q *queryNames) of(query string) string {
	name, _ := q.byBody.Load(sameQuery(query))
	s, _ := name.(string)
	return s
}

// value is what Postgres replaces with $1, $2… in its statistics, and those
// placeholders themselves.
var value = regexp.MustCompile(`'(?:[^']|'')*'|\$\d+|\b\d+(?:\.\d+)?\b`)

// sameQuery reduces a query to what its own SQL and Postgres's version of it
// have in common.
func sameQuery(sql string) string {
	sql = strings.TrimRight(strings.TrimSpace(sql), "; \n")
	return strings.Join(strings.Fields(value.ReplaceAllString(sql, "?")), " ")
}
