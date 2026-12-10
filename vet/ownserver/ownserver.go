// Package ownserver reports a service starting its own HTTP or gRPC server.
//
// One composition root: bootstrap.Run listens, serves, reports readiness,
// drains and shuts down, inside one shutdown budget. A server started by the
// service itself has none of that: no readiness 503 while it drains, no
// request deadline, no place in the shutdown order, and its listener is still
// open after bootstrap reports the process stopped. The service hands its
// handler back from bootstrap.Spec.Wire and its gRPC server from Spec.GRPC.
//
// What is reported is a call to one of the functions below, outside test
// files (tests start httptest servers and gRPC listeners on purpose):
//
//	net/http   ListenAndServe, ListenAndServeTLS, Serve, ServeTLS,
//	           (*Server).ListenAndServe, ListenAndServeTLS, Serve, ServeTLS
//	net        Listen, ListenTCP, ListenUnix
//	gRPC       (*grpc.Server).Serve
//
// Known gap: bootstrap has no TLS listener yet, so a service that terminates
// (m)TLS itself (dx-dataplane-proxy-go's cross-border server) has no SDK home
// for it; that call is a //dxvet:allow with this reason until it does.
package ownserver

import (
	"errors"
	"go/ast"
	"go/types"
	"strings"

	"golang.org/x/tools/go/analysis"
	"golang.org/x/tools/go/analysis/passes/inspect"
	"golang.org/x/tools/go/ast/inspector"
	"golang.org/x/tools/go/types/typeutil"

	"github.com/datakaveri/dx-common-go/vet/internal/allow"
)

// Analyzer is the ownserver check.
var Analyzer = &analysis.Analyzer{
	Name:     "ownserver",
	Doc:      "reports services starting their own HTTP or gRPC server; bootstrap.Run serves Spec.Wire's handler and Spec.GRPC's server",
	URL:      "https://datakaveri.github.io/dx-common-go-docs/next/enforcement-kit#ownserver",
	Requires: []*analysis.Analyzer{inspect.Analyzer},
	Run:      run,
}

// banned maps a function's types.Func.FullName to what the service does
// instead. Keyed by full name so a local variable or package that happens to
// be called "http" never matches.
var banned = map[string]string{
	"net/http.ListenAndServe":                httpAdvice,
	"net/http.ListenAndServeTLS":             httpAdvice,
	"net/http.Serve":                         httpAdvice,
	"net/http.ServeTLS":                      httpAdvice,
	"(*net/http.Server).ListenAndServe":      httpAdvice,
	"(*net/http.Server).ListenAndServeTLS":   httpAdvice,
	"(*net/http.Server).Serve":               httpAdvice,
	"(*net/http.Server).ServeTLS":            httpAdvice,
	"net.Listen":                             listenAdvice,
	"net.ListenTCP":                          listenAdvice,
	"net.ListenUnix":                         listenAdvice,
	"(*google.golang.org/grpc.Server).Serve": grpcAdvice,
}

const (
	httpAdvice   = "return the handler from bootstrap.Spec.Wire; bootstrap.Run serves it with readiness, drain and the shutdown budget"
	grpcAdvice   = "return the server from bootstrap.Spec.GRPC; bootstrap.Run serves and drains it"
	listenAdvice = "bootstrap.Run opens the listeners for Spec.Wire and Spec.GRPC"
)

func run(pass *analysis.Pass) (any, error) {
	ins, ok := pass.ResultOf[inspect.Analyzer].(*inspector.Inspector)
	if !ok {
		return nil, errors.New("inspect analyzer result missing")
	}
	rep := allow.New(pass)

	ins.Preorder([]ast.Node{(*ast.CallExpr)(nil)}, func(n ast.Node) {
		call, ok := n.(*ast.CallExpr)
		if !ok {
			return
		}
		if strings.HasSuffix(pass.Fset.File(call.Pos()).Name(), "_test.go") {
			return
		}
		fn, ok := typeutil.Callee(pass.TypesInfo, call).(*types.Func)
		if !ok {
			return
		}
		name := fn.FullName()
		advice, ok := banned[name]
		if !ok {
			return
		}
		rep.Report(call, "service starts its own server ("+shortName(name)+"): "+advice)
	})

	rep.Finish()
	return nil, nil
}

// shortName turns "(*net/http.Server).Serve" into "http.Server.Serve" for the
// message: the reader knows the package by its name, not its path.
func shortName(full string) string {
	s := strings.NewReplacer("(*", "", ")", "").Replace(full)
	if i := strings.LastIndex(s[:strings.LastIndex(s, ".")], "/"); i >= 0 {
		s = s[i+1:]
	}
	return s
}
