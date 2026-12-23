package jwt_test

import (
	"testing"

	"github.com/datakaveri/dx-common-go/platform/security/jwt"
)

func TestValidateAndIsLocalDevEnvFailClosedOutsideAllowlist(t *testing.T) {
	base := jwt.Config{
		Enabled:         true,
		JwksURL:         "https://idp.example/certs",
		Issuer:          "https://idp.example/realms/dx",
		Audience:        "dx",
		SkipExpiryCheck: true,
	}

	for _, env := range []string{"", "dev", "development", "local", "test", "DEV"} {
		if !jwt.IsLocalDevEnv(env) {
			t.Errorf("IsLocalDevEnv(%q) = false, want true", env)
		}
		t.Setenv("DX_ENV", env)
		if err := base.Validate(); err != nil {
			t.Errorf("DX_ENV=%q: SkipExpiryCheck should be permitted in local/dev, got %v", env, err)
		}
	}

	for _, env := range []string{"staging", "uat", "preprod", "live", "prod", "production", "prd-typo"} {
		if jwt.IsLocalDevEnv(env) {
			t.Errorf("IsLocalDevEnv(%q) = true, want false", env)
		}
		t.Setenv("DX_ENV", env)
		if err := base.Validate(); err == nil {
			t.Errorf("DX_ENV=%q: SkipExpiryCheck must fail closed outside local/dev", env)
		}
		// Internal DX services behind the gateway set jwt.enabled=false and
		// rely on workload_verifier, so Config{Enabled: false}.Validate() stays
		// valid while standalone BearerJWT panics fail-closed on !Enabled.
		if err := (jwt.Config{Enabled: false}).Validate(); err != nil {
			t.Errorf("DX_ENV=%q: gateway-only disabled JWT fallback must remain valid: %v", env, err)
		}
	}
}
