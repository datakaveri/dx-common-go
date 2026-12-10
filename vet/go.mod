// The vet module holds dxvet and its analyzers: the service rules a lint
// configuration cannot express. It is separate from dx-common-go so the
// analysis toolchain (golang.org/x/tools) never enters the dependency graph of
// the library or of a service that only builds against it. A service adds it
// as a Go tool (go get -tool …/vet/cmd/dxvet), which pins the analyzers to the
// same checkout as the library.
module github.com/datakaveri/dx-common-go/vet

go 1.26.5

require golang.org/x/tools v0.54.0

require (
	golang.org/x/mod v0.44.0 // indirect
	golang.org/x/sync v0.25.0 // indirect
)
