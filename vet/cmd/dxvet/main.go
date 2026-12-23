// Command dxvet runs the dx-common-go analyzers: the service rules that a
// lint configuration cannot express, because they need types or the shape of
// the code rather than an import path or an identifier.
//
// A service runs it via the dx CLI, which builds dxvet out-of-band so
// golang.org/x/tools never enters the service's own go.mod graph:
//
//	go run github.com/datakaveri/dx-common-go/cmd/dx vet ./...
//
// It also works as a vet tool (go vet -vettool=$(command -v dxvet) ./...).
//
// Analyzers:
//
//	sqlpaging  hand-written SQL LIMIT/OFFSET; page with dxsql Query.Paged(ctx, paging.Request)
//	ownserver  a service starting its own HTTP/gRPC server; bootstrap.Run serves it
//
// A known exception is written as //dxvet:allow <analyzer> <reason> on the
// reported line or the line above it. The reason is required, and a directive
// that suppresses nothing is itself reported, so the exceptions only shrink.
package main

import (
	"golang.org/x/tools/go/analysis/multichecker"

	"github.com/datakaveri/dx-common-go/vet/ownserver"
	"github.com/datakaveri/dx-common-go/vet/sqlpaging"
)

func main() {
	multichecker.Main(
		sqlpaging.Analyzer,
		ownserver.Analyzer,
	)
}
