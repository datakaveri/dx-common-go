package jwt

import (
	pjwt "github.com/datakaveri/dx-common-go/platform/security/jwt"
)

// Config aliases platform/security/jwt.Config so exported middleware structs
// expose a public platform type while internal validators stay unchanged.
type Config = pjwt.Config

func isLocalDevEnv(env string) bool {
	return pjwt.IsLocalDevEnv(env)
}
