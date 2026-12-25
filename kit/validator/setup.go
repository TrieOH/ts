package validator

import (
	"reflect"
	"regexp"
	"strings"
	"sync"
	"time"
	"unicode"
	"uuid"

	"github.com/TrieOH/ts/kit/errx"
	"github.com/TrieOH/ts/kit/patch"

	"github.com/go-playground/validator/v10"
)

// globalValidator is the shared instance used by Validate. The harness
// builds it at boot (SetupValidator); anything that validates first, like
// a test calling an operation directly, builds it on first use.
var (
	globalValidator *validator.Validate
	setupOnce       sync.Once
)

// SlugPattern is what the slug rule takes.
const SlugPattern = `^[a-z0-9][a-z0-9_-]{0,37}[a-z0-9]$`

var slugRe = regexp.MustCompile(SlugPattern)

func getValidator() *validator.Validate {
	setupOnce.Do(func() {
		if globalValidator == nil {
			SetupValidator()
		}
	})
	return globalValidator
}

// patchValue is what a patch.Field holds, nil when it was left out or null.
func patchValue(field reflect.Value) any {
	value := field.FieldByName("Value")
	if value.IsNil() {
		return nil
	}
	return value.Elem().Interface()
}

func SetupValidator() *validator.Validate {
	var v = validator.New()
	err := v.RegisterValidation("uuid7", func(fl validator.FieldLevel) bool {
		vv := fl.Field().String()

		u, err := uuid.Parse(vv)
		if err != nil {
			return false
		}

		// stdlib uuid has no Version(): the version is the high nibble of byte 6 (RFC 9562 §4.2).
		return u[6]>>4 == 7
	})
	if err != nil {
		errx.Exit(err, "failed to register uuid7 validator")
	}

	// Custom password validation - requires uppercase, number, and symbol
	err = v.RegisterValidation("passwd", func(fl validator.FieldLevel) bool {
		password := fl.Field().String()
		var hasUpper, hasNumber, hasSymbol bool

		for _, c := range password {
			switch {
			case unicode.IsUpper(c):
				hasUpper = true
			case unicode.IsNumber(c):
				hasNumber = true
			case unicode.IsPunct(c) || unicode.IsSymbol(c):
				hasSymbol = true
			}
		}

		return hasUpper && hasNumber && hasSymbol
	})
	if err != nil {
		errx.Exit(err, "failed to register passwd validator")
	}

	err = v.RegisterValidation("slug", func(fl validator.FieldLevel) bool { return slugRe.MatchString(fl.Field().String()) })
	if err != nil {
		errx.Exit(err, "failed to register slug validator")
	}

	// A PATCH field's rules are about the value it was sent.
	v.RegisterCustomTypeFunc(patchValue,
		patch.Field[string]{}, patch.Field[bool]{}, patch.Field[int]{}, patch.Field[int64]{},
		patch.Field[float64]{}, patch.Field[time.Time]{}, patch.Field[uuid.UUID]{})

	// Use JSON field names for better API responses
	v.RegisterTagNameFunc(func(fld reflect.StructField) string {
		name, _, _ := strings.Cut(fld.Tag.Get("json"), ",")
		if name == "-" {
			return ""
		}
		if name == "" {
			return fld.Name
		}
		return name
	})

	globalValidator = v
	return v
}
