// Package keycloak is a fake Keycloak realm for tests.
//
// The implementation lives in internal/testkeycloak so core SDK unit tests can
// use it without creating a module cycle; this package re-exports it for
// services importing github.com/datakaveri/dx-common-go/dxtest/keycloak.
package keycloak

import (
	"crypto/rsa"
	"testing"

	"github.com/datakaveri/dx-common-go/internal/testkeycloak"
)

// PrimaryKID is the key id the realm signs with until Rotate is called.
const PrimaryKID = testkeycloak.PrimaryKID

// RotatedKID is the key id introduced by Rotate.
const RotatedKID = testkeycloak.RotatedKID

// Realm is a running fake Keycloak realm.
type Realm = testkeycloak.Realm

// New starts a fake realm serving a JWKS and a token endpoint.
func New(t *testing.T) *Realm {
	t.Helper()
	return testkeycloak.New(t)
}

// GenerateKey generates a fresh RSA signing key for tests.
func GenerateKey(t *testing.T) *rsa.PrivateKey {
	t.Helper()
	return testkeycloak.GenerateKey(t)
}
