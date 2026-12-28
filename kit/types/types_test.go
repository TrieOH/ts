package types_test

import (
	"encoding/json"
	"fmt"
	"strings"
	"testing"

	"github.com/TrieOH/ts/kit/patch"
	"github.com/TrieOH/ts/kit/types"
	"github.com/TrieOH/ts/kit/validator"
)

// takes reads text as a T from JSON, the way a request is, and says what it
// became and whether it's valid.
func takes[T ~string](t *testing.T, text string) (T, bool) {
	t.Helper()
	body, err := json.Marshal(map[string]string{"v": text})
	if err != nil {
		t.Fatal(err)
	}
	var in struct {
		V *T `json:"v"`
	}
	err = json.Unmarshal(body, &in)
	if err != nil {
		t.Fatalf("read %q: %v", text, err)
	}
	validator.Normalize(&in)
	return *in.V, validator.Validate(&in) == nil
}

func check[T ~string](t *testing.T, good, bad []string) {
	t.Helper()
	for _, s := range good {
		if _, ok := takes[T](t, s); !ok {
			t.Errorf("%q was refused", s)
		}
	}
	for _, s := range bad {
		if _, ok := takes[T](t, s); ok {
			t.Errorf("%q was taken", s)
		}
	}
}

func TestEmail(t *testing.T) {
	check[types.Email](t,
		[]string{"a@x.dev", "first.last+tag@mail.example.com", "  Sophia@X.Dev\n", "o'neil@x.dev", strings.Repeat("a", 60) + "@x.dev"},
		[]string{"", " ", "a", "@", "a@", "@x.dev", "a b@x.dev", "Ana <a@x.dev>", "a@x.dev,b@x.dev", "a@x.dev\nBcc: b@x.dev", strings.Repeat("a", 250) + "@x.dev"})
	if got, _ := takes[types.Email](t, "  Sophia@X.Dev\n"); got != "sophia@x.dev" {
		t.Errorf("read as %q", got)
	}
}

func TestURL(t *testing.T) {
	check[types.URL](t,
		[]string{"https://trieoh.com", "http://localhost:3000/callback?x=1#y", "https://x.dev/" + strings.Repeat("a", 2000)},
		[]string{"", "trieoh.com", "/callback", "javascript:alert(1)", "ftp://x.dev/a", "data:text/html,x", "https://", "https://x.dev/" + strings.Repeat("a", 2048)})
}

func TestImage(t *testing.T) {
	check[types.Image](t,
		[]string{
			"", // no picture
			"https://cdn.trieoh.com/a.png",
			"signatures/image.webp",
			"events/0195f3a1-7c2e-7a10-9d3b-0a1b2c3d4e5f/logo/0195f3a1-scti.jpeg",
			"profiles/images/0195f3a1-WhatsApp-Image-2026-08-18-at-14.56.07.jpeg",
		},
		[]string{
			" ", "a b.png", "/etc/passwd", "../secret.png", "events/../../x.png", "events//x.png", "javascript:alert(1)",
			"data:image/svg+xml,x", "//evil.dev/x.png", "https://", "https:///x.png", "https://x.dev/a b", "a\nb", `a"onerror="x`, strings.Repeat("a", 2049),
		})
}

func TestPassword(t *testing.T) {
	check[types.Password](t,
		[]string{"Abcdef1!", "Ünïcode-Pass1", strings.Repeat("a", 69) + "A1!"},
		[]string{"", "Abc1!", "abcdefg1!", "Abcdefgh!", "Abcdefg12", strings.Repeat("a", 70) + "A1!"})
	p := types.Password("Abcdef1!")
	for _, printed := range []string{fmt.Sprint(p), fmt.Sprintf("%v %s %#v %q", p, p, p, p), fmt.Sprintf("%+v", struct{ P types.Password }{p})} {
		if strings.Contains(printed, "Abcdef1!") {
			t.Errorf("it printed: %s", printed)
		}
	}
}

func TestABadPasswordIsNeverRepeated(t *testing.T) {
	in := struct {
		P types.Password `json:"secret_word"`
	}{"hunter2"}
	err := validator.Validate(&in)
	if err == nil {
		t.Fatal("it was taken")
	}
	out, _ := json.Marshal(err)
	if strings.Contains(string(out)+err.Error(), "hunter2") {
		t.Errorf("the answer has it: %s", out)
	}
}

func TestSlug(t *testing.T) {
	check[types.Slug](t,
		[]string{"ab", "my-app_2", "0x", strings.Repeat("a", 39)},
		[]string{"", "a", "-ab", "ab-", "Ab", "a b", "a/b", "a.b", "..", "ab\n", "café", strings.Repeat("a", 40)})
}

func TestAPatchFollowsTheRules(t *testing.T) {
	type body struct {
		Logo  patch.Field[types.Image] `json:"logo"`
		Email patch.Field[types.Email] `json:"email"`
	}
	for text, ok := range map[string]bool{
		`{}`:                              true,
		`{"logo":null,"email":null}`:      true,
		`{"logo":"a/b.png"}`:              true,
		`{"logo":"../b.png"}`:             false,
		`{"email":"nope"}`:                false,
		`{"email":""}`:                    false,
		`{"email":" A@X.dev ","logo":""}`: true,
	} {
		var in body
		err := json.Unmarshal([]byte(text), &in)
		if err != nil {
			t.Fatal(err)
		}
		validator.Normalize(&in)
		err = validator.Validate(&in)
		if (err == nil) != ok {
			t.Errorf("%s: %v, want ok=%v", text, err, ok)
		}
	}
}

// Whatever a client sends, reading it twice changes nothing more, and nothing
// valid could leave its place in a header, a path or a page.
func FuzzValues(f *testing.F) {
	for _, s := range []string{"a@x.dev", " A@X.DEV", "events/a.png", "../a", "https://x.dev", "ab", "İ@x.dev"} {
		f.Add(s)
	}
	f.Fuzz(func(t *testing.T, s string) {
		email, ok := takes[types.Email](t, s)
		if again, _ := takes[types.Email](t, string(email)); again != email {
			t.Errorf("%q became %q, then %q", s, email, again)
		}
		if ok && strings.ContainsAny(string(email), "\r\n \x00") {
			t.Errorf("email %q", email)
		}
		if image, ok := takes[types.Image](t, s); ok && (strings.ContainsAny(string(image), "\r\n \x00") || strings.HasPrefix(string(image), "/")) {
			t.Errorf("image %q", image)
		}
		if slug, ok := takes[types.Slug](t, s); ok && strings.ContainsAny(string(slug), "/.\r\n %?#") {
			t.Errorf("slug %q", slug)
		}
	})
}

func TestPlainTextIsCleaned(t *testing.T) {
	for in, want := range map[string]types.PlainText{
		"  two\r\nlines\tand a tab ":      "two\nlines\tand a tab",
		"nul\x00 and \x1b[31mescape":      "nul and [31mescape",
		"\u202egnp.exe\u202c, z\u200bero": "gnp.exe, zero",
		"<b>kept</b> as é typed 👩‍👧":      "<b>kept</b> as é typed 👩‍👧",
		"\x00 \n ":                        "",
	} {
		if got, ok := takes[types.PlainText](t, in); got != want || !ok {
			t.Errorf("%q became %q (%v), want %q", in, got, ok, want)
		}
	}
	if got := types.Clean("broken \xff utf-8"); got != "broken  utf-8" {
		t.Errorf("Clean left %q", got)
	}
}
