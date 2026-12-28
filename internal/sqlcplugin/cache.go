package sqlcplugin

import (
	"fmt"
	"strconv"
	"strings"
	"time"

	"github.com/TrieOH/ts/internal/queries"
)

// cached writes the method of a query with @cache or @purge around the one
// that runs it, and returns what that one is called. A query with neither
// keeps its name.
func (r *renderer) cached(q queries.Query, m method, params, args string) (string, error) {
	if q.Cache == 0 && len(q.Purges) == 0 {
		return q.Name, nil
	}
	result, err := r.resultType(q, m)
	if err != nil {
		return "", err
	}
	inner := "run" + q.Name
	var about []string
	if q.About != "" {
		name, err := r.name(q, m, q.About, "", "")
		if err != nil {
			return "", fmt.Errorf("@cache %w", err)
		}
		about = []string{name}
	}
	memory, edge, err := r.purges(q, m, result)
	if err != nil {
		return "", err
	}

	fmt.Fprintf(&r.body, "\nfunc (d *DB) %s(%s) ", q.Name, params)
	call := "d." + inner + "(" + args + ")"
	if result == "" {
		fmt.Fprintf(&r.body, "error {\n\terr := %s\n\tif err != nil {\n\t\treturn err\n\t}\n%s%s\treturn nil\n}\n", call, memory, edge)
		return inner, nil
	}
	fmt.Fprintf(&r.body, "(%s, error) {\n", result)
	if q.Cache > 0 {
		r.uses["cache"], r.uses["results"], r.uses["time"] = true, true, true
		names := "nil"
		if len(about) > 0 {
			names = "[]string{" + strings.Join(about, ", ") + "}"
		}
		fmt.Fprintf(&r.body, "\tout, err := cache.Read(ctx, d.results, cache.Key(%q%s), %s, %s, func(ctx context.Context) (%s, error) {\n\t\treturn %s\n\t})\n",
			q.Name, strings.TrimPrefix(args, "ctx"), goDuration(q.Cache), names, result, call)
	} else {
		fmt.Fprintf(&r.body, "\tout, err := %s\n", call)
	}
	fmt.Fprintf(&r.body, "\tif err != nil {\n\t\treturn out, err\n\t}\n")
	if memory+edge != "" {
		body := memory + edge
		if strings.HasPrefix(result, "*") && strings.Contains(body, "out.") {
			body = "\tif out != nil {\n" + body + "\t}\n"
		}
		r.body.WriteString(body)
	}
	value := "out"
	switch {
	case q.Cache == 0:
	case strings.HasPrefix(result, "*"):
		value = "cache.Copy(out)"
	case strings.HasPrefix(result, "[]"):
		value = "append(" + result + "{}, out...)"
	}
	fmt.Fprintf(&r.body, "\treturn %s, nil\n}\n", value)
	return inner, nil
}

// goDuration writes a duration the way people do: 60*time.Second.
func goDuration(d time.Duration) string {
	switch {
	case d%time.Hour == 0:
		return strconv.Itoa(int(d/time.Hour)) + " * time.Hour"
	case d%time.Minute == 0:
		return strconv.Itoa(int(d/time.Minute)) + " * time.Minute"
	}
	return strconv.Itoa(int(d/time.Second)) + " * time.Second"
}

// resultType is what the query's method returns besides the error, "" for
// nothing.
func (r *renderer) resultType(q queries.Query, m method) (string, error) {
	switch q.Kind {
	case "exec", "batchexec":
		return "", nil
	case "execrows":
		if q.NotFound != "" {
			return "", nil
		}
		return "int64", nil
	}
	row := strings.TrimPrefix(m.results[0], "[]")
	_, isStruct := r.rows.structs[row]
	model, _, err := r.returns(q, row, isStruct)
	switch {
	case err != nil:
		return "", err
	case q.Kind == "many":
		return "[]" + model, nil
	case isStruct || q.Optional:
		return "*" + model, nil
	}
	return model, nil
}

// purges are the lines that drop what a query changed: from this process's
// memory, and from the edge the names it knows, which drops them here too.
func (r *renderer) purges(q queries.Query, m method, result string) (memory, edge string, err error) {
	var here, there []string
	for _, entry := range q.Purges {
		name, err := r.name(q, m, entry, result, "out")
		if err != nil {
			return "", "", fmt.Errorf("@purge %w", err)
		}
		plain, _, _ := strings.Cut(entry, "(")
		if r.edge[plain] {
			there = append(there, name)
		} else {
			here = append(here, name)
		}
	}
	if len(here) > 0 {
		r.uses["cache"] = true
		memory = "\tcache.Forget(ctx, " + strings.Join(here, ", ") + ")\n"
	}
	if len(there) > 0 {
		r.uses["httpcache"] = true
		edge = "\thttpcache.Purge(ctx, " + strings.Join(there, ", ") + ")\n"
	}
	return memory, edge, nil
}

// name is the expression of an entry like Todo(id): each argument is a param
// of the query, a field of its result (res.owner_id) or a word in quotes.
func (r *renderer) name(q queries.Query, m method, entry, result, out string) (string, error) {
	r.uses["cachetags"] = true
	name, rest, has := strings.Cut(entry, "(")
	if !has {
		return "cachetags." + name, nil
	}
	var args []string
	for arg := range strings.SplitSeq(strings.TrimSuffix(rest, ")"), ",") {
		arg = strings.TrimSpace(arg)
		if strings.HasPrefix(arg, `"`) || strings.HasPrefix(arg, "'") {
			args = append(args, strconv.Quote(strings.Trim(arg, `"'`)))
			continue
		}
		var expr string
		if field, ok := strings.CutPrefix(arg, "res."); ok {
			expr = r.resultField(strings.TrimPrefix(result, "*"), field, out)
		} else {
			expr = r.param(m, arg)
		}
		if expr == "" {
			return "", fmt.Errorf("%s: %s has no %s", entry, q.Name, arg)
		}
		args = append(args, expr)
	}
	return "cachetags." + name + "(" + strings.Join(args, ", ") + ")", nil
}

// param is the expression of the query's param called name.
func (r *renderer) param(m method, name string) string {
	name = strings.ReplaceAll(name, "_", "")
	for _, p := range m.params {
		for _, f := range r.rows.structs[p.typ] {
			if same(f.name, name) {
				return p.name + "." + f.name
			}
		}
		if same(p.name, name) {
			return p.name
		}
	}
	return ""
}

func (r *renderer) resultField(typ, name, out string) string {
	if out == "" {
		return ""
	}
	name = strings.ReplaceAll(name, "_", "")
	fields := r.rows.structs[typ]
	if model, ok := strings.CutPrefix(typ, "models."); ok {
		fields = r.models.structs[model]
	}
	for _, f := range fields {
		if same(f.name, name) {
			return out + "." + f.name
		}
	}
	return ""
}
