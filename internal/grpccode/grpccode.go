// Package grpccode finds a gRPC status code anywhere in an error chain.
//
// It is internal because two public packages need it and neither should
// export it: the logger (platform/observability/log) reads the code to add a
// grpc_code fact and to rank a downstream failure, and the legacy logging
// package keeps a deprecated forwarder. Exporting it from the logger put a
// gRPC type into the public API of a package every service imports, whether
// or not it speaks gRPC. The public home for gRPC codes is platform/grpc.
package grpccode

import (
	"errors"

	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
)

// Of reports the gRPC status code anywhere in err's chain. Unlike status.Code
// it looks through fmt.Errorf("%w") wrapping.
func Of(err error) (codes.Code, bool) {
	var se interface{ GRPCStatus() *status.Status }
	if errors.As(err, &se) {
		if s := se.GRPCStatus(); s != nil {
			return s.Code(), true
		}
	}
	return codes.OK, false
}
