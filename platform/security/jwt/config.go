// Package jwt holds the public configuration contract for Bearer JWT and OIDC
// token verification.
//
// Layer: L0 (kernel). Imports the Go standard library only so both
// platform/http/middleware and service configuration structs can embed or name
// Config without pulling JWKS or HTTP runtime dependencies into L0.
package jwt

import (
	"errors"
	"fmt"
	"os"
	"strings"
	"time"
)

// maxLeewaySeconds bounds clock-skew tolerance so misconfiguration cannot
// silently accept long-expired tokens.
const maxLeewaySeconds = 300

// Config carries all settings needed to validate Bearer JWTs from Keycloak or
// an OpenID Connect provider.
type Config struct {
	// JwksURL is the full URL to the provider's JWKS endpoint, e.g.
	// http://keycloak:8080/realms/iudx/protocol/openid-connect/certs.
	JwksURL string `mapstructure:"jwks_url"`
	// Issuer must match the "iss" claim in incoming tokens, e.g.
	// http://localhost:8180/realms/iudx.
	Issuer string `mapstructure:"issuer"`
	// Audience must match the "aud" claim (client_id or resource server).
	Audience string `mapstructure:"audience"`
	// LeewaySeconds is added to expiry/nbf/iat checks to account for clock skew.
	LeewaySeconds int `mapstructure:"leeway_seconds"`
	// RefreshInterval controls how often the JWKS cache is refreshed. Unset (or
	// non-positive) selects a 5-minute default.
	RefreshInterval time.Duration `mapstructure:"refresh_interval"`
	// Enabled controls whether JWT validation is active. Set false only in
	// local development or unit tests.
	Enabled bool `mapstructure:"enabled"`
	// SkipExpiryCheck accepts tokens whose exp has passed for long local dev
	// sessions. Signature, algorithm, issuer, audience, nbf and iat remain
	// enforced. Refused outside local dev/test DX_ENV settings.
	SkipExpiryCheck bool `mapstructure:"skip_expiry_check"`
}

// Validate checks that the configuration is safe to use. Issuer and Audience
// are mandatory when validation is enabled: skipping them allows tokens from
// other realms or intended for other services to be accepted.
func (c Config) Validate() error {
	if !c.Enabled {
		return nil
	}
	if c.JwksURL == "" {
		return errors.New("jwt config: jwks_url is required when jwt is enabled")
	}
	if c.Issuer == "" {
		return errors.New("jwt config: issuer is required when jwt is enabled")
	}
	if c.Audience == "" {
		return errors.New("jwt config: audience is required when jwt is enabled")
	}
	if c.LeewaySeconds < 0 || c.LeewaySeconds > maxLeewaySeconds {
		return fmt.Errorf("jwt config: leeway_seconds must be between 0 and %d", maxLeewaySeconds)
	}
	if env := os.Getenv("DX_ENV"); c.SkipExpiryCheck && !IsLocalDevEnv(env) {
		return errors.New("jwt config: skip_expiry_check is not allowed when DX_ENV=" + env)
	}
	return nil
}

// IsLocalDevEnv reports whether DX_ENV permits local-only authentication
// shortcuts (jwt.enabled=false or skip_expiry_check=true). Only an unset
// variable or an explicit dev/local/test label qualifies; staging, uat,
// preprod, prod, production, and any unrecognised spelling fail closed.
func IsLocalDevEnv(env string) bool {
	switch strings.ToLower(strings.TrimSpace(env)) {
	case "", "dev", "development", "local", "test":
		return true
	default:
		return false
	}
}
