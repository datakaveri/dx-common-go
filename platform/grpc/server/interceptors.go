package server

import (
	"context"
	"errors"
	"log/slog"
	"net/http"
	"runtime/debug"
	"time"

	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/metadata"
	"google.golang.org/grpc/status"

	"github.com/datakaveri/dx-common-go/internal/auth"
	"github.com/datakaveri/dx-common-go/internal/auth/subjectmap"
	dxheaders "github.com/datakaveri/dx-common-go/internal/transport/headers"
	dxgrpc "github.com/datakaveri/dx-common-go/platform/grpc"
	dxlog "github.com/datakaveri/dx-common-go/platform/observability/log"
	"github.com/datakaveri/dx-common-go/platform/security/identity"
	"github.com/datakaveri/dx-common-go/platform/security/workload"
)

// subjectInterceptor reads the X-Subject-* metadata and puts the user on the
// context, mirroring what auth/resolver does for HTTP.
//
// ORDERING IS THE CONTROL. The headers are unsigned (ROADMAP P0-17 stage 2), so
// this interceptor performs no authentication and cannot. It runs AFTER
// workloadInterceptor, which verifies the calling workload's credential and
// rejects a caller that is not on the subject_asserters list. Reordering these
// two — or installing this one alone — would trust whatever the caller put in
// the metadata, so the chain in server.go is not a stylistic choice.
//
// A call asserting no subject is legitimate: a service acting on its own behalf
// has no user, and the handler decides whether it needs one.
func subjectInterceptor() grpc.UnaryServerInterceptor {
	return func(ctx context.Context, req any, _ *grpc.UnaryServerInfo, handler grpc.UnaryHandler) (any, error) {
		md, _ := metadata.FromIncomingContext(ctx)
		user, err := dxheaders.Parse(dxgrpc.MDToHeader(md))
		switch {
		case err == nil:
			// Belt and braces against a future reordering: a subject is only
			// honoured behind a verified workload, exactly as on the HTTP path.
			if _, verified := workload.From(ctx); !verified {
				return nil, status.Error(codes.Unauthenticated,
					"subject metadata requires a verified workload caller")
			}
			// Publish both the legacy DxUser (for services not yet migrated) and
			// the platform Subject (via subjectmap, matching HTTP middleware.Resolve)
			// so migrated gRPC handlers read identity.From(ctx) directly.
			ctx = auth.WithUser(ctx, user)
			if sub, ok := subjectmap.FromUser(user); ok {
				ctx = identity.With(ctx, sub)
			}
			return handler(ctx, req)
		case errors.Is(err, dxheaders.ErrNoSubject):
			return handler(ctx, req)
		default:
			return nil, status.Error(codes.Unauthenticated, "invalid subject metadata")
		}
	}
}

// workloadInterceptor authenticates the CALLING SERVICE (ADR-06).
//
// It mirrors platform/security/workload.Middleware: same Verifier, same
// Enforcement semantics, same metric. A separate policy here would mean the
// P0-2 rollout had to be performed twice and could be half-applied.
func workloadInterceptor(v *workload.Verifier, log *slog.Logger) grpc.UnaryServerInterceptor {
	return func(ctx context.Context, req any, info *grpc.UnaryServerInfo, handler grpc.UnaryHandler) (any, error) {
		md, _ := metadata.FromIncomingContext(ctx)
		h := dxgrpc.MDToHeader(md)

		p, err := v.VerifyRequest(&http.Request{Header: h})
		if err != nil {
			// There is no fallback and no permissive rung. A verifier either
			// enforces or does not exist (ROADMAP P0-17 stage 1), and with the
			// shared HMAC gone there is nothing left to degrade to.
			log.WarnContext(ctx, "workload verification failed",
				slog.String("method", info.FullMethod), dxlog.Err(err))
			return nil, status.Error(codes.Unauthenticated, "workload verification failed")
		}
		// A verified caller may only assert a subject if it is on the asserter
		// list. The right to call is not the right to impersonate.
		if dxheaders.Asserts(h) && !v.MayAssertSubject(p) {
			return nil, status.Errorf(codes.PermissionDenied,
				"workload %q may not assert a subject", p.ID)
		}
		return handler(workload.With(ctx, p), req)
	}
}

// recoveryInterceptor turns a panic into an error.
//
// Outermost in the chain: without it one nil dereference in any handler or
// later interceptor takes the whole process down, and a gRPC server hosts every
// internal call a service serves.
func recoveryInterceptor(log *slog.Logger) grpc.UnaryServerInterceptor {
	return func(ctx context.Context, req any, info *grpc.UnaryServerInfo, handler grpc.UnaryHandler) (resp any, err error) {
		defer func() {
			if r := recover(); r != nil {
				log.ErrorContext(ctx, "panic in grpc handler",
					slog.String("method", info.FullMethod),
					slog.Any("panic", r),
					slog.String("stack", string(debug.Stack())))
				err = status.Error(codes.Internal, "internal error")
				resp = nil
			}
		}()
		return handler(ctx, req)
	}
}

// requestIDKey is the metadata key a caller's request id arrives under: the
// HTTP header X-Request-ID, lower-cased as gRPC metadata keys are.
const requestIDKey = "x-request-id"

// maxRequestIDLen bounds a caller-supplied id, as the HTTP stack does: long
// enough for any real id, short enough that it cannot bloat every log line.
const maxRequestIDLen = 128

// correlationInterceptor adds the caller's request id, when it sent one, to the
// call's log correlation attributes (platform/observability/log.With). Every
// line logged under the call, by the platform or the handler, then joins the
// HTTP request that caused it. Trace and span ids need nothing here: the log
// pipeline reads them from the span the gRPC stats handler started.
func correlationInterceptor() grpc.UnaryServerInterceptor {
	return func(ctx context.Context, req any, _ *grpc.UnaryServerInfo, handler grpc.UnaryHandler) (any, error) {
		md, _ := metadata.FromIncomingContext(ctx)
		if ids := md.Get(requestIDKey); len(ids) > 0 && ids[0] != "" && len(ids[0]) <= maxRequestIDLen {
			ctx = dxlog.With(ctx, slog.String("request_id", ids[0]))
		}
		return handler(ctx, req)
	}
}

// loggingInterceptor records one line per call at debug, and errors at warn.
func loggingInterceptor(log *slog.Logger) grpc.UnaryServerInterceptor {
	return func(ctx context.Context, req any, info *grpc.UnaryServerInfo, handler grpc.UnaryHandler) (any, error) {
		start := time.Now()
		resp, err := handler(ctx, req)
		attrs := []slog.Attr{
			slog.String("method", info.FullMethod),
			slog.Duration("took", time.Since(start)),
			slog.String("code", status.Code(err).String()),
		}
		if err != nil {
			log.LogAttrs(ctx, slog.LevelWarn, "grpc call failed", append(attrs, dxlog.Err(err))...)
		} else {
			log.LogAttrs(ctx, slog.LevelDebug, "grpc call", attrs...)
		}
		return resp, err
	}
}

type wrappedServerStream struct {
	grpc.ServerStream
	ctx context.Context
}

func (s *wrappedServerStream) Context() context.Context { return s.ctx }

func withStreamCtx(ss grpc.ServerStream, ctx context.Context) grpc.ServerStream {
	return &wrappedServerStream{ServerStream: ss, ctx: ctx}
}

func recoveryStreamInterceptor(log *slog.Logger) grpc.StreamServerInterceptor {
	return func(srv any, ss grpc.ServerStream, info *grpc.StreamServerInfo, handler grpc.StreamHandler) (err error) {
		defer func() {
			if r := recover(); r != nil {
				log.ErrorContext(ss.Context(), "panic in grpc stream handler",
					slog.String("method", info.FullMethod),
					slog.Any("panic", r),
					slog.String("stack", string(debug.Stack())))
				err = status.Error(codes.Internal, "internal error")
			}
		}()
		return handler(srv, ss)
	}
}

func correlationStreamInterceptor() grpc.StreamServerInterceptor {
	return func(srv any, ss grpc.ServerStream, _ *grpc.StreamServerInfo, handler grpc.StreamHandler) error {
		ctx := ss.Context()
		md, _ := metadata.FromIncomingContext(ctx)
		if ids := md.Get(requestIDKey); len(ids) > 0 && ids[0] != "" && len(ids[0]) <= maxRequestIDLen {
			ss = withStreamCtx(ss, dxlog.With(ctx, slog.String("request_id", ids[0])))
		}
		return handler(srv, ss)
	}
}

func loggingStreamInterceptor(log *slog.Logger) grpc.StreamServerInterceptor {
	return func(srv any, ss grpc.ServerStream, info *grpc.StreamServerInfo, handler grpc.StreamHandler) error {
		start := time.Now()
		err := handler(srv, ss)
		ctx := ss.Context()
		attrs := []slog.Attr{
			slog.String("method", info.FullMethod),
			slog.Duration("took", time.Since(start)),
			slog.String("code", status.Code(err).String()),
		}
		if err != nil {
			log.LogAttrs(ctx, slog.LevelWarn, "grpc stream failed", append(attrs, dxlog.Err(err))...)
		} else {
			log.LogAttrs(ctx, slog.LevelDebug, "grpc stream", attrs...)
		}
		return err
	}
}

func workloadStreamInterceptor(v *workload.Verifier, log *slog.Logger) grpc.StreamServerInterceptor {
	return func(srv any, ss grpc.ServerStream, info *grpc.StreamServerInfo, handler grpc.StreamHandler) error {
		ctx := ss.Context()
		md, _ := metadata.FromIncomingContext(ctx)
		h := dxgrpc.MDToHeader(md)
		p, err := v.VerifyRequest(&http.Request{Header: h})
		if err != nil {
			log.WarnContext(ctx, "workload verification failed",
				slog.String("method", info.FullMethod), dxlog.Err(err))
			return status.Error(codes.Unauthenticated, "workload verification failed")
		}
		if dxheaders.Asserts(h) && !v.MayAssertSubject(p) {
			return status.Errorf(codes.PermissionDenied,
				"workload %q may not assert a subject", p.ID)
		}
		return handler(srv, withStreamCtx(ss, workload.With(ctx, p)))
	}
}

func subjectStreamInterceptor() grpc.StreamServerInterceptor {
	return func(srv any, ss grpc.ServerStream, _ *grpc.StreamServerInfo, handler grpc.StreamHandler) error {
		ctx := ss.Context()
		md, _ := metadata.FromIncomingContext(ctx)
		user, err := dxheaders.Parse(dxgrpc.MDToHeader(md))
		switch {
		case err == nil:
			if _, verified := workload.From(ctx); !verified {
				return status.Error(codes.Unauthenticated,
					"subject metadata requires a verified workload caller")
			}
			ctx = auth.WithUser(ctx, user)
			if sub, ok := subjectmap.FromUser(user); ok {
				ctx = identity.With(ctx, sub)
			}
			return handler(srv, withStreamCtx(ss, ctx))
		case errors.Is(err, dxheaders.ErrNoSubject):
			return handler(srv, ss)
		default:
			return status.Error(codes.Unauthenticated, "invalid subject metadata")
		}
	}
}
