package middleware

import (
	"net/http"

	"github.com/datakaveri/dx-common-go/internal/auth"
)

// This file is the ONLY place the platform reads the legacy auth types. Keeping
// it separate makes the transitional surface a single file to delete in Wave 4,
// rather than a set of imports scattered through the middleware package.

func authFromCtx(r *http.Request) (auth.DxUser, bool) {
	return auth.UserFromCtx(r.Context())
}
