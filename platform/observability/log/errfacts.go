package log

import (
	"context"
	"errors"
	"log/slog"

	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
)

// ErrorKey is the attribute key an error is logged under.
const ErrorKey = "error"

// Err is the one way to log an error:
//
//	s.log.WarnContext(ctx, "credits provisioning failed", dxlog.Err(err))
//
// The line gets the error's message under "error", followed by the facts in
// its chain that a reader filters on:
//
//	dependency  which upstream failed  (platform/errors.Dependency)
//	target      where it was reached
//	grpc_code   the gRPC status code, e.g. Unavailable
//	timeout     true when the cause is a context deadline
//
// so "dx-user is down" is dependency=dx-user grpc_code=Unavailable, not a
// substring of a long gRPC message. Err(nil) adds nothing.
func Err(err error) slog.Attr {
	if err == nil {
		return slog.Attr{}
	}
	return slog.Any(ErrorKey, err)
}

// dependencyFacts is implemented by platform/errors.DependencyError. Looked up
// by method, not by type, so this L0 package imports no other platform package.
type dependencyFacts interface {
	DependencyFacts() (name, target string)
}

// appendErrorFacts appends the facts of err's chain after its "error" attr.
func appendErrorFacts(dst []slog.Attr, err error) []slog.Attr {
	var dep dependencyFacts
	if errors.As(err, &dep) {
		name, target := dep.DependencyFacts()
		dst = append(dst, slog.String("dependency", name))
		if target != "" {
			dst = append(dst, slog.String("target", target))
		}
	}
	if code, ok := GRPCCode(err); ok {
		dst = append(dst, slog.String("grpc_code", code.String()))
	}
	if errors.Is(err, context.DeadlineExceeded) {
		dst = append(dst, slog.Bool("timeout", true))
	}
	return dst
}

// GRPCCode reports the gRPC status code anywhere in err's chain. Unlike
// status.Code it looks through fmt.Errorf("%w") wrapping.
func GRPCCode(err error) (codes.Code, bool) {
	var se interface{ GRPCStatus() *status.Status }
	if errors.As(err, &se) {
		if s := se.GRPCStatus(); s != nil {
			return s.Code(), true
		}
	}
	return codes.OK, false
}

// IsDependencyFailure reports whether err is another service being down or
// slow: something this service handled and that clears by itself, not a bug
// in it. Such failures are logged at WARN. ERROR is for what a person has to
// fix (LOGGING standard).
//
// A dependency that answered with a non-transient gRPC code (PermissionDenied,
// InvalidArgument, Internal …) is not one: that is a misconfiguration or a bug
// on one side, and stays ERROR.
func IsDependencyFailure(err error) bool {
	if errors.Is(err, context.DeadlineExceeded) {
		return true
	}
	if code, ok := GRPCCode(err); ok {
		switch code {
		case codes.Unavailable, codes.DeadlineExceeded, codes.ResourceExhausted, codes.Aborted:
			return true
		}
		return false
	}
	var dep dependencyFacts
	return errors.As(err, &dep)
}
