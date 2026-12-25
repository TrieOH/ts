package database

import (
	"context"
	"strings"

	"github.com/exaring/otelpgx"
)

// queryName names a query's span after its sqlc query ("GetUserByID"), so
// traces tell queries apart. A statement without a sqlc name (BEGIN,
// hand-written SQL) keeps its first word, like "SELECT".
//
// Only spans use it. On the duration metric, a name per query would multiply
// the series by the hundreds of queries we have.
func queryName(ctx context.Context, sql string) string {
	rest, ok := strings.CutPrefix(strings.TrimSpace(sql), "-- name: ")
	if ok {
		line, _, _ := strings.Cut(rest, "\n")
		fields := strings.Fields(line)
		if len(fields) == 2 && strings.HasPrefix(fields[1], ":") {
			return fields[0]
		}
	}
	return otelpgx.SQLOperationName(ctx, sql)
}
