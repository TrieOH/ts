package identityx

import (
	"testing"

	"github.com/caarlos0/env/v11"
)

// The block reads its variables unprefixed, as a named field of a
// Backend's config struct, and turns into the SDK client config.
func TestConfigBlock(t *testing.T) {
	var cfg struct {
		IdentityX Config
	}
	err := env.ParseWithOptions(&cfg, env.Options{Environment: map[string]string{
		"IDENTITY_X_URL":        "http://identityx:8080",
		"IDENTITY_X_API_KEY":    "idx_v1_x",
		"IDENTITY_X_PROJECT_ID": "019e4675-3b42-7d39-9a5e-7ba39715a1d3",
		"IDENTITY_X_ISSUER":     "https://id.example",
	}})
	if err != nil {
		t.Fatalf("parse: %v", err)
	}

	got := cfg.IdentityX.sdk(true)
	if got.BaseURL != "http://identityx:8080" || got.APIKey != "idx_v1_x" || got.Issuer != "https://id.example" || !got.Debug {
		t.Errorf("sdk config = %+v", got)
	}
	if got.ProjectID.String() != "019e4675-3b42-7d39-9a5e-7ba39715a1d3" {
		t.Errorf("ProjectID = %q", got.ProjectID)
	}
}
