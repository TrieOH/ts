// Package backendtest has the checks that every Backend's generated code has
// to pass, for one test in its internal/app.
package backendtest

import (
	"cmp"
	"errors"
	"fmt"
	"net/http"
	"reflect"
	"regexp"
	"slices"
	"testing"
	"time"

	"github.com/TrieOH/ts/kit/backend/identityx"
	"github.com/TrieOH/ts/kit/database"
	"github.com/TrieOH/ts/kit/httpserver"
	"github.com/TrieOH/ts/kit/openapispec"
	"github.com/TrieOH/ts/kit/testdb"

	idx "github.com/TrieOH/TheTree/sdk/go/IdentityX"

	fp "github.com/MintzyG/problematic"
)

// Generated is what ts generates for a Backend, and what it comes from.
type Generated struct {
	Spec       []byte
	Operations []openapispec.Operation // problems.Operations
	// Errors is the Backend's mapper, with its own switch if it has one.
	Errors      fp.ErrorMapper
	Constraints map[string]error // problems.Constraints()
	// Statuses are the constraints that answer with another status than their
	// kind's: 409 for a unique one or an exclusion, 400 for a check.
	Statuses map[string]int
	// Migrations is where they are, from the test's folder.
	Migrations string
	// Unauthorized are the errors of the Backend's own authentication, on top
	// of the kit's.
	Unauthorized []error
	// Forbidden are the errors that refuse somebody signed in before the
	// operation, like identityx.LegalGuard's.
	Forbidden []error
	// IdentityX says that people sign in with IdentityX, through the kit's
	// module.
	IdentityX bool
}

// Check runs every check. The one of the constraints needs a database, and is
// skipped in -short mode.
func Check(t *testing.T, g Generated) {
	t.Helper()
	t.Run("operations match the spec", g.operations)
	t.Run("constraints match the schema", g.schema)
	t.Run("constraint errors have a problem", g.constraints)
	t.Run("authentication errors have a problem", g.authentication)
}

// The auth chains are built from the generated operations, not from the
// spec, so the two must say the same.
func (g Generated) operations(t *testing.T) {
	want, err := openapispec.Operations(g.Spec)
	if err != nil {
		t.Fatal(err)
	}
	slices.SortFunc(want, func(a, b openapispec.Operation) int {
		return cmp.Or(cmp.Compare(a.Path, b.Path), cmp.Compare(a.Method, b.Method))
	})
	if len(want) == 0 || !reflect.DeepEqual(g.Operations, want) {
		t.Errorf("the generated operations and the spec differ (%d and %d): run ts gen", len(g.Operations), len(want))
	}
}

// A constraint missing from the registry would answer a generic 500, and an
// entry naming nothing is one renamed or dropped.
func (g Generated) schema(t *testing.T) {
	missing, unknown, err := database.RegistryDrift(t.Context(), testdb.Postgres(t, g.Migrations), g.Constraints)
	if err != nil {
		t.Fatal(err)
	}
	if len(missing) > 0 {
		t.Errorf("constraints with no named error: %v", missing)
	}
	if len(unknown) > 0 {
		t.Errorf("entries naming no constraint in the schema: %v", unknown)
	}
}

// unique are the names of unique indexes and exclusions.
var unique = regexp.MustCompile(`^(uniq|idx|excl)_|_(key|idx)$`)

// Every constraint's named error answers with a problem of its own status.
// The name says which kind it is.
func (g Generated) constraints(t *testing.T) {
	for name, named := range g.Constraints {
		class, want := database.ErrCheckViolation, http.StatusBadRequest
		if unique.MatchString(name) {
			class, want = database.ErrUniqueViolation, http.StatusConflict
		}
		if status, ok := g.Statuses[name]; ok {
			want = status
		}
		// The bare error catches a missing case; the violation checks the
		// mapper still finds the named error inside it.
		for _, err := range []error{named, &database.ViolationError{Named: named, Class: class}} {
			if got := g.Errors(err).Status; got != want {
				t.Errorf("%s (%v): got %d, want %d", name, named, got, want)
			}
		}
	}
}

// Every error that can refuse a request before its operation answers with its
// problem, never the generic 500: the middleware writes them through the
// mapper.
func (g Generated) authentication(t *testing.T) {
	refused := slices.Concat([]error{httpserver.ErrMissingBearer, httpserver.ErrMissingAPIKey, httpserver.ErrNoCredentials}, g.Unauthorized)
	if g.IdentityX {
		refused = append(refused,
			&idx.InvalidTokenError{Cause: errors.New("token is malformed")},
			&idx.InvalidTokenError{Cause: &idx.KeyNotFoundError{Kid: "k1"}},
			&idx.TokenExpiredError{ExpiredAt: time.Now()},
			&idx.TokenNotYetValidError{ValidAt: time.Now()},
			&idx.InvalidIssuerError{Got: "x", Expected: "y"},
			identityx.ErrInvalidAPIKey, identityx.ErrAPIKeysNotAccepted, identityx.ErrEmailNotVerified,
		)
		unasked := fmt.Errorf("%w: %w", identityx.ErrIntrospectionFailed, errors.New("dial tcp: refused"))
		if got := g.Errors(unasked).Status; got != http.StatusServiceUnavailable {
			t.Errorf("%v: got %d, want 503", unasked, got)
		}
	}
	for _, err := range refused {
		if got := g.Errors(err).Status; got != http.StatusUnauthorized {
			t.Errorf("%v: got %d, want 401", err, got)
		}
	}
	for _, err := range g.Forbidden {
		if got := g.Errors(err).Status; got != http.StatusForbidden {
			t.Errorf("%v: got %d, want 403", err, got)
		}
	}
}
