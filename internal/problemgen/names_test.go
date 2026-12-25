package problemgen

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestNames(t *testing.T) {
	for name, want := range map[string][3]string{
		"NotFound":           {"not-found", "Not Found", "ErrNotFound"},
		"APIKeysNotAccepted": {"api-keys-not-accepted", "API Keys Not Accepted", "ErrAPIKeysNotAccepted"},
		"InvalidKID":         {"invalid-kid", "Invalid KID", "ErrInvalidKID"},
		"OAuthGitHubEmail":   {"oauth-github-email", "OAuth GitHub Email", "ErrOAuthGitHubEmail"},
		"DuplicateOAuth":     {"duplicate-oauth", "Duplicate OAuth", "ErrDuplicateOAuth"},
		"Gone":               {"gone", "Gone", "ErrGone"},
	} {
		slug, title, goErr := Names(name, false)
		if got := [3]string{slug, title, goErr}; got != want {
			t.Errorf("Names(%s) = %q, want %q", name, got, want)
		}
	}
	_, _, typed := Names("PurchaseStatus", true)
	if typed != "PurchaseStatusError" {
		t.Errorf("with members the error is %s, want a type", typed)
	}
}

// TestProblemSaysOnlyWhatDiffers pins that a problem without its slug, title
// and error generates the same as one that writes them.
func TestProblemSaysOnlyWhatDiffers(t *testing.T) {
	const written = `
components:
  schemas:
    PaymentRejected:
      x-problem:
        slug: payment-rejected
        status: 400
        title: Payment Rejected
        description: The provider refused it.
        error: ErrPaymentRejected
        constraints: [uniq_payment]
        detail: the provider refused this card; try another one
`
	short := strings.NewReplacer("        slug: payment-rejected\n", "", "        title: Payment Rejected\n", "", "        error: ErrPaymentRejected\n", "").Replace(written)
	outputs := func(own string) (string, string) {
		t.Helper()
		specPath := fixture(t, own, spec)
		err := os.WriteFile(filepath.Join(filepath.Dir(specPath), "go.mod"), []byte("module svc\n"), 0o600)
		if err != nil {
			t.Fatal(err)
		}
		_, src := generate(t, specPath)
		bundle, err := Bundle(specPath)
		if err != nil {
			t.Fatal(err)
		}
		return string(bundle), src
	}
	wantBundle, wantSrc := outputs(written)
	bundle, src := outputs(short)
	if bundle != wantBundle {
		t.Errorf("the bundle differs:\n%s\nwant:\n%s", bundle, wantBundle)
	}
	if src != wantSrc {
		t.Errorf("the Go code differs:\n%s\nwant:\n%s", src, wantSrc)
	}
	if !strings.Contains(src, "ErrPaymentRejected") {
		t.Error("a problem with a detail has an error")
	}
}
