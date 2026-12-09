package bootstrap

import (
	"log/slog"

	"github.com/datakaveri/dx-common-go/platform/config"
	dxlog "github.com/datakaveri/dx-common-go/platform/observability/log"
)

// newLogger builds the service logger from the log_level and log_format keys.
//
// It exists so that the logger CANNOT be built before config is loaded: the
// ordering is owned by bootstrap rather than by each service's main(). Three
// services (dx-audit-go, dx-subscription-go, dx-gateway-go) called
// zap.NewProduction() before config.Load and so ignored log_level entirely;
// that is not a mistake anyone avoids by being careful, it is a consequence of
// the boot sequence being hand-written 18 times.
//
// Everything about the logger itself (format, shape, redaction, sampling,
// context correlation) belongs to platform/observability/log. This function
// only maps config onto it. An unknown level is an error: the operator asked
// for something specific, and running at info instead would hide that.
func newLogger(base config.Base, service, version string) (*slog.Logger, error) {
	return dxlog.New(dxlog.Config{
		Level:   base.LogLevel,
		Format:  base.LogFormat,
		Service: service,
		Version: version,
	})
}
