// Package schema reads what the migrations of a backend leave in its database,
// without running them: every constraint and unique index, with the names
// Postgres gives to those that have none.
package schema

import (
	"errors"
	"maps"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
)

// Kind is what a constraint is.
type Kind string

const (
	Unique     Kind = "unique" // a constraint, or an index alone
	Check      Kind = "check"
	Exclude    Kind = "exclude"
	ForeignKey Kind = "foreign key"
	PrimaryKey Kind = "primary key"
	Index      Kind = "index" // one that isn't unique
)

// Constraint is a constraint or an index.
type Constraint struct {
	Name  string
	Table string
	Kind  Kind
	// Text is its definition, without its name.
	Text string
	// References is the table a foreign key points at.
	References string
	// Unnamed says the migration gives it no name, so Postgres chose it.
	Unnamed bool
	// File is the migration it comes from.
	File string

	columns []string // of its table, that it reads
}

// NeedsError says that data somebody sends can violate it, so it needs a named
// error: without one the answer is a 500.
func (c Constraint) NeedsError() bool {
	return c.Kind == Unique || c.Kind == Check || c.Kind == Exclude
}

// Read reads the migrations in dir, in order. There are none if it doesn't
// exist.
func Read(dir string) (map[string]Constraint, error) {
	entries, err := os.ReadDir(dir)
	if errors.Is(err, os.ErrNotExist) {
		return map[string]Constraint{}, nil
	}
	if err != nil {
		return nil, err
	}
	r := reader{columns: map[string][]string{}, constraints: map[string]Constraint{}}
	for _, e := range entries { // sorted by name
		if !strings.HasSuffix(e.Name(), ".sql") {
			continue
		}
		raw, err := os.ReadFile(filepath.Join(dir, e.Name())) //nolint:gosec // the backend's own migrations
		if err != nil {
			return nil, err
		}
		r.file = e.Name()
		up, _, _ := strings.Cut(string(raw), "-- +goose Down")
		for _, stmt := range split(clean(up), ';') {
			r.statement(stmt)
		}
	}
	return r.constraints, nil
}

type reader struct {
	file        string
	columns     map[string][]string // by table
	constraints map[string]Constraint
}

const ident = `(?:public\.)?"?(\w+)"?`

var (
	createTable = regexp.MustCompile(`(?is)^CREATE\s+(?:UNLOGGED\s+)?TABLE\s+(?:IF\s+NOT\s+EXISTS\s+)?` + ident + `\s*\((.*)\)`)
	dropTable   = regexp.MustCompile(`(?is)^DROP\s+TABLE\s+(?:IF\s+EXISTS\s+)?(.*)`)
	alterTable  = regexp.MustCompile(`(?is)^ALTER\s+TABLE\s+(?:IF\s+EXISTS\s+)?(?:ONLY\s+)?` + ident + `\s+(.*)`)
	createIndex = regexp.MustCompile(`(?is)^CREATE\s+(UNIQUE\s+)?INDEX\s+(?:CONCURRENTLY\s+)?(?:IF\s+NOT\s+EXISTS\s+)?` + ident + `\s+ON\s+(?:ONLY\s+)?` + ident + `(.*)`)
	alterIndex  = regexp.MustCompile(`(?is)^ALTER\s+INDEX\s+(?:IF\s+EXISTS\s+)?` + ident + `\s+RENAME\s+TO\s+` + ident)
	dropIndex   = regexp.MustCompile(`(?is)^DROP\s+INDEX\s+(?:CONCURRENTLY\s+)?(?:IF\s+EXISTS\s+)?(.*)`)

	renameTable      = regexp.MustCompile(`(?is)^RENAME\s+TO\s+` + ident)
	renameConstraint = regexp.MustCompile(`(?is)^RENAME\s+CONSTRAINT\s+` + ident + `\s+TO\s+` + ident)
	renameColumn     = regexp.MustCompile(`(?is)^RENAME\s+(?:COLUMN\s+)?` + ident + `\s+TO\s+` + ident)
	dropConstraint   = regexp.MustCompile(`(?is)^DROP\s+CONSTRAINT\s+(?:IF\s+EXISTS\s+)?` + ident)
	dropColumn       = regexp.MustCompile(`(?is)^DROP\s+(?:COLUMN\s+)?(?:IF\s+EXISTS\s+)?` + ident)
	add              = regexp.MustCompile(`(?is)^ADD\s+(?:COLUMN\s+)?(?:IF\s+NOT\s+EXISTS\s+)?(.*)`)

	named           = regexp.MustCompile(`(?is)^CONSTRAINT\s+` + ident + `\s+(.*)`)
	tableConstraint = regexp.MustCompile(`(?is)^(PRIMARY\s+KEY|UNIQUE|CHECK|FOREIGN\s+KEY|EXCLUDE)\b(.*)`)
	usingIndex      = regexp.MustCompile(`(?is)\bUSING\s+INDEX\s+` + ident)
	column          = regexp.MustCompile(`(?is)^"?(\w+)"?\s+\S`)
	// inline finds a column's own constraints, with their name if they have
	// one.
	inline     = regexp.MustCompile(`(?i)(?:\bCONSTRAINT\s+"?(\w+)"?\s+)?\b(PRIMARY\s+KEY|UNIQUE|CHECK|REFERENCES)\b`)
	references = regexp.MustCompile(`(?is)\bREFERENCES\s+` + ident)
	word       = regexp.MustCompile(`\w+`)
	quoted     = regexp.MustCompile(`'[^']*'`)
)

func (r *reader) statement(stmt string) {
	if m := createTable.FindStringSubmatch(stmt); m != nil {
		r.table(lower(m[1]), split(m[2], ','))
		return
	}
	if m := dropTable.FindStringSubmatch(stmt); m != nil {
		for _, name := range names(m[1]) {
			delete(r.columns, name)
			r.drop(func(c Constraint) bool { return c.Table == name || c.References == name })
		}
		return
	}
	if m := createIndex.FindStringSubmatch(stmt); m != nil {
		kind := Index
		if m[1] != "" {
			kind = Unique
		}
		r.add(Constraint{Name: lower(m[2]), Table: lower(m[3]), Kind: kind, Text: m[4]})
		return
	}
	if m := alterIndex.FindStringSubmatch(stmt); m != nil {
		r.rename(m[1], m[2])
		return
	}
	if m := dropIndex.FindStringSubmatch(stmt); m != nil {
		for _, name := range names(m[1]) {
			delete(r.constraints, name)
		}
		return
	}
	if m := alterTable.FindStringSubmatch(stmt); m != nil {
		table := lower(m[1])
		for _, action := range split(m[2], ',') {
			table = r.alter(table, action)
		}
	}
}

// table reads the parts of a CREATE TABLE. Its columns come first, because
// what Postgres calls a constraint depends on them.
func (r *reader) table(table string, parts []string) {
	if _, exists := r.columns[table]; exists {
		return // IF NOT EXISTS
	}
	r.columns[table] = nil
	var constraints []string
	for _, part := range parts {
		if named.MatchString(part) || tableConstraint.MatchString(part) {
			constraints = append(constraints, part)
		} else if m := column.FindStringSubmatch(part); m != nil {
			r.columns[table] = append(r.columns[table], lower(m[1]))
		}
	}
	for _, part := range parts {
		if !slices.Contains(constraints, part) {
			r.inline(table, part)
		}
	}
	for _, part := range constraints {
		r.constraint(table, part)
	}
}

// alter does one action of an ALTER TABLE, and gives the table's name after it.
func (r *reader) alter(table, action string) string {
	if m := renameTable.FindStringSubmatch(action); m != nil {
		to := lower(m[1])
		r.columns[to] = r.columns[table]
		delete(r.columns, table)
		for name, c := range r.constraints {
			if c.Table == table {
				c.Table = to
			}
			if c.References == table {
				c.References = to
			}
			r.constraints[name] = c
		}
		return to
	}
	if m := renameConstraint.FindStringSubmatch(action); m != nil {
		r.rename(m[1], m[2])
		return table
	}
	if m := renameColumn.FindStringSubmatch(action); m != nil {
		r.renameColumn(table, lower(m[1]), lower(m[2]))
		return table
	}
	if m := dropConstraint.FindStringSubmatch(action); m != nil {
		delete(r.constraints, lower(m[1]))
		return table
	}
	if m := dropColumn.FindStringSubmatch(action); m != nil {
		// Postgres drops with it every constraint and index that reads it.
		col := lower(m[1])
		r.columns[table] = slices.DeleteFunc(r.columns[table], func(c string) bool { return c == col })
		r.drop(func(c Constraint) bool { return c.Table == table && slices.Contains(c.columns, col) })
		return table
	}
	if m := add.FindStringSubmatch(action); m != nil {
		if named.MatchString(m[1]) || tableConstraint.MatchString(m[1]) {
			r.constraint(table, m[1])
		} else if col := column.FindStringSubmatch(m[1]); col != nil && !slices.Contains(r.columns[table], lower(col[1])) {
			r.columns[table] = append(r.columns[table], lower(col[1]))
			r.inline(table, m[1])
		}
	}
	return table
}

// constraint reads a constraint that stands on its own in a table.
func (r *reader) constraint(table, part string) {
	c := Constraint{Table: table}
	if m := named.FindStringSubmatch(part); m != nil {
		c.Name, part = lower(m[1]), m[2]
	}
	m := tableConstraint.FindStringSubmatch(part)
	if m == nil {
		return // NOT NULL
	}
	c.Kind, c.Text = kindOf(m[1]), part
	if u := usingIndex.FindStringSubmatch(part); u != nil {
		// The index becomes the constraint, under the constraint's name.
		index := lower(u[1])
		c.Text = r.constraints[index].Text
		if c.Name == "" {
			c.Name = index
		}
		delete(r.constraints, index)
	}
	r.add(c, r.read(table, firstParens(c.Text))...)
}

// inline reads the constraints in a column's definition.
func (r *reader) inline(table, part string) {
	m := column.FindStringSubmatch(part)
	if m == nil {
		return
	}
	col := lower(m[1])
	// A default or a check can have these words in quotes.
	blank := quoted.ReplaceAllStringFunc(part, func(s string) string { return strings.Repeat(" ", len(s)) })
	found := inline.FindAllStringSubmatchIndex(blank, -1)
	for i, at := range found {
		end := len(part)
		if i+1 < len(found) {
			end = found[i+1][0]
		}
		c := Constraint{Table: table, Kind: kindOf(blank[at[4]:at[5]]), Text: col + " " + part[at[4]:end]}
		if at[2] >= 0 {
			c.Name = lower(part[at[2]:at[3]])
		}
		cols := []string{col}
		if c.Kind == Check {
			cols = r.read(table, part[at[5]:end])
		}
		r.add(c, cols...)
	}
}

// add keeps c, under the name Postgres gives it if it has none. cols are what
// that name is made of.
func (r *reader) add(c Constraint, cols ...string) {
	c.File = r.file
	c.columns = r.read(c.Table, c.Text)
	if m := references.FindStringSubmatch(c.Text); m != nil {
		c.References = lower(m[1])
	}
	if c.Name == "" {
		c.Unnamed = true
		c.Name = r.choose(c.Table, c.Kind, cols)
	}
	r.constraints[c.Name] = c
}

// choose names a constraint as Postgres does: table_column_key, and with a
// number at the end if that is taken.
func (r *reader) choose(table string, kind Kind, cols []string) string {
	label := map[Kind]string{Unique: "key", Check: "check", Exclude: "excl", ForeignKey: "fkey", PrimaryKey: "pkey"}[kind]
	of := strings.Join(cols, "_")
	if kind == PrimaryKey || kind == Check && len(cols) != 1 {
		of = ""
	}
	for n := 0; ; n++ {
		end := label
		if n > 0 {
			end += strconv.Itoa(n)
		}
		name := fit(table, of, end)
		if _, taken := r.constraints[name]; !taken {
			return name
		}
	}
}

// fit joins the parts of a name in the 63 bytes Postgres has for it, by
// shortening the longer of the first two.
func fit(table, cols, label string) string {
	room := 63 - len(label) - 1
	if cols != "" {
		room--
	}
	for len(table)+len(cols) > room {
		if len(table) > len(cols) {
			table = table[:len(table)-1]
		} else {
			cols = cols[:len(cols)-1]
		}
	}
	if cols != "" {
		table += "_" + cols
	}
	return table + "_" + label
}

func (r *reader) drop(gone func(Constraint) bool) {
	maps.DeleteFunc(r.constraints, func(_ string, c Constraint) bool { return gone(c) })
}

func (r *reader) rename(from, to string) {
	from, to = lower(from), lower(to)
	if c, ok := r.constraints[from]; ok {
		delete(r.constraints, from)
		c.Name, c.Unnamed = to, false
		r.constraints[to] = c
	}
}

func (r *reader) renameColumn(table, from, to string) {
	old := regexp.MustCompile(`(?i)\b` + from + `\b`)
	for i, col := range r.columns[table] {
		if col == from {
			r.columns[table][i] = to
		}
	}
	for name, c := range r.constraints {
		if c.Table == table && slices.Contains(c.columns, from) {
			c.Text = old.ReplaceAllString(c.Text, to)
			c.columns = r.read(table, c.Text)
			r.constraints[name] = c
		}
	}
}

// read is which columns of a table some SQL names, in the order it does.
func (r *reader) read(table, sql string) []string {
	var out []string
	for _, w := range word.FindAllString(quoted.ReplaceAllString(sql, ""), -1) {
		if w = lower(w); slices.Contains(r.columns[table], w) && !slices.Contains(out, w) {
			out = append(out, w)
		}
	}
	return out
}

func kindOf(keyword string) Kind {
	switch strings.ToUpper(strings.Fields(keyword)[0]) {
	case "UNIQUE":
		return Unique
	case "CHECK":
		return Check
	case "EXCLUDE":
		return Exclude
	case "PRIMARY":
		return PrimaryKey
	}
	return ForeignKey
}

func lower(s string) string { return strings.ToLower(s) }

// names are the names in a list, like DROP TABLE's.
func names(list string) []string {
	parts := split(list, ',')
	out := make([]string, 0, len(parts))
	for _, part := range parts {
		name, _, _ := strings.Cut(strings.TrimPrefix(part, "public."), " ")
		out = append(out, lower(strings.Trim(name, `"`)))
	}
	return out
}

// firstParens is what is inside the first parentheses.
func firstParens(sql string) string {
	start := strings.IndexByte(sql, '(')
	if start < 0 {
		return ""
	}
	depth := 0
	for i := start; i < len(sql); i++ {
		switch sql[i] {
		case '(':
			depth++
		case ')':
			depth--
			if depth == 0 {
				return sql[start+1 : i]
			}
		}
	}
	return sql[start+1:]
}

// split cuts SQL at every sep outside of parentheses and quotes.
func split(sql string, sep byte) []string {
	var out []string
	depth, start, inQuotes := 0, 0, false
	part := func(end int) {
		if s := strings.TrimSpace(sql[start:end]); s != "" {
			out = append(out, s)
		}
	}
	for i := range len(sql) {
		switch c := sql[i]; {
		case c == '\'':
			inQuotes = !inQuotes // '' closes and opens again
		case inQuotes:
		case c == '(':
			depth++
		case c == ')':
			depth--
		case c == sep && depth == 0:
			part(i)
			start = i + 1
		}
	}
	part(len(sql))
	return out
}

var dollar = regexp.MustCompile(`^\$\w*\$`)

// clean takes out the comments, and the bodies in dollar quotes: what a
// function or a DO block does isn't read.
func clean(sql string) string {
	var b strings.Builder
	for i := 0; i < len(sql); {
		rest := sql[i:]
		skip := func(end string) {
			if at := strings.Index(rest[1:], end); at >= 0 {
				i += 1 + at + len(end)
			} else {
				i = len(sql)
			}
			b.WriteByte(' ')
		}
		switch {
		case strings.HasPrefix(rest, "--"):
			skip("\n")
		case strings.HasPrefix(rest, "/*"):
			skip("*/")
		case rest[0] == '$' && dollar.MatchString(rest):
			skip(dollar.FindString(rest))
		case rest[0] == '\'':
			end := strings.IndexByte(rest[1:], '\'')
			if end < 0 {
				end = len(rest) - 2
			}
			b.WriteString(rest[:end+2])
			i += end + 2
		default:
			b.WriteByte(rest[0])
			i++
		}
	}
	return b.String()
}
