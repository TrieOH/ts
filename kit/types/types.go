// Package types is the types of what people send that means the same in every
// Backend: an email is an email everywhere. A type carries its own rules, so a
// field that has one needs no validate tag but required:
//
//	type InviteInput struct {
//		Email types.Email `json:"email" validate:"required"`
//	}
//
// Rules are the validator's (validator.Ruled), and ts gen writes them into the
// spec. Two more methods are optional: Normalize, which runs first and puts a
// value in its one form (validator.Normalize), and Validate, which runs last
// and checks what no rule can say (validator.Checked). A Backend declares the types only it has the same way, in its models.
package types

import (
	"errors"
	"regexp"
	"strings"
	"unicode"

	"github.com/TrieOH/ts/kit/validator"
)

// Email is an email address. It's kept without capitals, so two spellings of an
// address are one.
type Email string

func (Email) Rules() string { return "email,min=3,max=254" }

// Normalize drops the spaces around it and its capitals.
func (e Email) Normalize() Email { return Email(strings.ToLower(strings.TrimSpace(string(e)))) }

// URL is a web address, http or https.
type URL string

func (URL) Rules() string { return "http_url,max=2048" }

// Image is a picture: the key of one in our storage, or its web address. The
// empty text is no picture, which clears one.
type Image string

func (Image) Rules() string { return "max=2048" }

var (
	errImage = errors.New("must be a web address or the key of an uploaded image")
	imageKey = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._/-]*$`)
	webImage = regexp.MustCompile(`^https?://[^\s/]+[^\s]*$`)
)

func (i Image) Validate() error {
	s := string(i)
	if s == "" || webImage.MatchString(s) || imageKey.MatchString(s) && !strings.Contains(s, "..") && !strings.Contains(s, "//") {
		return nil
	}
	return errImage
}

// Password is one somebody chooses for an account. It never prints.
type Password string

func (Password) Rules() string { return "passwd,min=8,max=72" }

func (Password) String() string   { return "[password]" }
func (Password) GoString() string { return "[password]" }

// Slug names something in a URL: 2 to 39 lowercase letters, digits, hyphens
// and underscores, a letter or a digit at both ends.
type Slug string

func (Slug) Rules() string { return "slug" }

// PlainText is text one person types and another one reads. It's kept without
// what plain text doesn't have (see Clean).
type PlainText string

func (PlainText) Rules() string { return "" }

func (t PlainText) Normalize() PlainText { return PlainText(Clean(string(t))) }

// Clean trims s and drops what plain text doesn't have: broken UTF-8, control
// characters other than line breaks and tabs, and the invisible marks that
// reorder or hide text.
func Clean(s string) string {
	s = strings.ReplaceAll(strings.ToValidUTF8(s, ""), "\r\n", "\n")
	return strings.TrimSpace(strings.Map(func(r rune) rune {
		switch {
		case r == '\n' || r == '\t':
			return r
		case unicode.IsControl(r), unicode.Is(unicode.Bidi_Control, r), r == '\u200b', r == '\ufeff':
			return -1
		}
		return r
	}, s))
}

// ParseEmail is the address in a text that didn't come from a request's body,
// cleaned the same way, and whether it is one.
func ParseEmail(s string) (Email, bool) {
	e := Email(s).Normalize()
	return e, validator.Validate(struct{ E *Email }{&e}) == nil
}
