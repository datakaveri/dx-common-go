package logging

import (
	"go.uber.org/zap"
	"google.golang.org/grpc/codes"

	"github.com/datakaveri/dx-common-go/internal/grpccode"
	dxlog "github.com/datakaveri/dx-common-go/platform/observability/log"
)

// ErrorFields returns the field that describes err on a log line.
//
// It returns only zap.Error(err) now: the platform pipeline expands an error
// into its dependency, target, grpc_code and timeout facts itself, so adding
// them here as well would write each key twice.
//
// Deprecated: use platform/observability/log.Err with a *slog.Logger.
func ErrorFields(err error) []zap.Field {
	if err == nil {
		return nil
	}
	return []zap.Field{zap.Error(err)}
}

// GRPCCode reports the gRPC status code anywhere in err's chain.
//
// Deprecated: removed with the legacy tree (roadmap Phase 6). dxlog.Err
// already logs the code as grpc_code; to act on a downstream's failure, use
// platform/grpc.FromStatus, which maps it onto the platform error taxonomy.
func GRPCCode(err error) (codes.Code, bool) { return grpccode.Of(err) }

// IsDependencyFailure reports whether err is another service being down or
// slow.
//
// Deprecated: use platform/observability/log.IsDependencyFailure.
func IsDependencyFailure(err error) bool { return dxlog.IsDependencyFailure(err) }
