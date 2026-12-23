package apiguard_test

import (
	"fmt"
	"go/ast"
	"go/importer"
	"go/parser"
	"go/token"
	"go/types"
	"strings"
	"testing"

	"github.com/datakaveri/dx-common-go/vet/apiguard"
)

const module = "example.com/sdk"

// Sources type-checked in memory: a third-party library, an SDK type in
// another package of the module, and the package under test.
var sources = map[string]string{
	"example.org/lib": `package lib
type Client struct{}
type Code int
type Tracer interface{ Trace() }
`,
	"example.com/sdk/internal/priv": `package priv
import "example.org/lib"
type Hidden struct{ Name string }
type Outcome int
type Leaky struct{ C *lib.Client }
`,
	"example.com/sdk/pub": `package pub
import "example.com/sdk/internal/priv"
// DirectInternalLeak exposes an unimportable internal type with no public alias.
type DirectInternalLeak struct{ H priv.Hidden }
// Outcome re-exports an internal type under a public SDK name, which callers CAN import.
type Outcome = priv.Outcome
func Handle() Outcome { return 0 }
// LeakyReexport re-exports an internal struct whose field leaks a third-party type.
type LeakyReexport = priv.Leaky
`,
	"example.com/sdk/other": `package other
import "example.org/lib"
// Wrapper is checked where it is declared, not where it is used.
type Wrapper struct{ C *lib.Client }
// Box is generic: its type argument belongs to the signature that uses it.
type Box[T any] struct{ V T }
`,
	"example.com/sdk/svc": `package svc

import (
	"context"

	"example.com/sdk/other"
	"example.org/lib"
)

// Clean uses only the standard library and SDK types.
func Clean(ctx context.Context, w other.Wrapper) error { return nil }

// Open leaks in a parameter.
func Open(c *lib.Client) error { return nil }

// Codes leaks inside a composite type.
func Codes() map[string][]lib.Code { return nil }

// Old leaks too.
//
// Deprecated: use Clean.
func Old(t lib.Tracer) {}

// Store has an exported leaking field, an unexported one, and methods.
type Store struct {
	// Client is reachable.
	Client *lib.Client
	hidden *lib.Client
}

// Raw leaks in a result.
func (s *Store) Raw() *lib.Client { return s.hidden }

func (s *Store) internal() *lib.Client { return nil }

// Hooks is an interface with a leaking method.
type Hooks interface {
	OnTrace(lib.Tracer)
}

// Alias re-exports a foreign type, which is the leak itself.
type Alias = lib.Code

// Generic leaks through a type argument of an SDK type.
func Generic() other.Box[lib.Code] { return other.Box[lib.Code]{} }

func unexported(c *lib.Client) {}
`,
}

// memImporter type-checks the in-memory sources on demand and falls back to
// the compiler's export data for the standard library.
type memImporter struct {
	fset  *token.FileSet
	pkgs  map[string]*types.Package
	files map[string][]*ast.File
	std   types.Importer
}

func (m *memImporter) Import(path string) (*types.Package, error) {
	if p, ok := m.pkgs[path]; ok {
		return p, nil
	}
	src, ok := sources[path]
	if !ok {
		return m.std.Import(path)
	}
	f, err := parser.ParseFile(m.fset, path+".go", src, parser.ParseComments)
	if err != nil {
		return nil, err
	}
	conf := types.Config{Importer: m}
	p, err := conf.Check(path, m.fset, []*ast.File{f}, nil)
	if err != nil {
		return nil, fmt.Errorf("%s: %w", path, err)
	}
	m.pkgs[path] = p
	m.files[path] = []*ast.File{f}
	return p, nil
}

func load(t *testing.T, path string) (*types.Package, []*ast.File) {
	t.Helper()
	fset := token.NewFileSet()
	m := &memImporter{fset: fset, pkgs: map[string]*types.Package{}, files: map[string][]*ast.File{},
		std: importer.ForCompiler(fset, "source", nil)}
	p, err := m.Import(path)
	if err != nil {
		t.Fatal(err)
	}
	return p, m.files[path]
}

func TestScanFindsEveryExportedLeakOnce(t *testing.T) {
	p, files := load(t, "example.com/sdk/svc")
	var got []string
	for _, f := range apiguard.Scan(p, files, module) {
		got = append(got, fmt.Sprintf("%s %s %v", f.Symbol, f.Foreign, f.Deprecated))
	}
	want := []string{
		"Alias example.org/lib.Code false",
		"Codes example.org/lib.Code false",
		"Generic example.org/lib.Code false",
		"Hooks.OnTrace example.org/lib.Tracer false",
		"Old example.org/lib.Tracer true",
		"Open example.org/lib.Client false",
		"Store.Client example.org/lib.Client false",
		"Store.Raw example.org/lib.Client false",
	}
	if strings.Join(got, "\n") != strings.Join(want, "\n") {
		t.Errorf("findings:\n%s\nwant:\n%s", strings.Join(got, "\n"), strings.Join(want, "\n"))
	}
}

// The SDK type that wraps a foreign one is reported in its own package, not
// again in every package that mentions it.
func TestScanReportsAWrapperWhereItIsDeclared(t *testing.T) {
	p, files := load(t, "example.com/sdk/other")
	got := apiguard.Scan(p, files, module)
	if len(got) != 1 || got[0].Symbol != "Wrapper.C" {
		t.Fatalf("findings = %v, want only Wrapper.C", got)
	}
}

func TestCheck(t *testing.T) {
	p, files := load(t, "example.com/sdk/svc")
	findings := apiguard.Scan(p, files, module)

	entries, err := apiguard.ParseAllow(strings.NewReader(`
# comment
svc Store hatch the store's documented escape hatch
svc Old deprecated going away
svc Open deprecated says deprecated here but not in its godoc
svc Gone hatch nothing matches this any more
`))
	if err != nil {
		t.Fatal(err)
	}

	var got []string
	for _, pr := range apiguard.Check(findings, entries, module) {
		switch {
		case pr.Finding != nil && pr.Entry != nil:
			got = append(got, "not-deprecated "+pr.Finding.Symbol)
		case pr.Finding != nil:
			got = append(got, "unlisted "+pr.Finding.Symbol)
		default:
			got = append(got, "stale "+pr.Entry.Symbol)
		}
	}
	want := []string{
		"unlisted Alias",
		"unlisted Codes",
		"unlisted Generic",
		"unlisted Hooks.OnTrace",
		"not-deprecated Open",
		// Store covers Store.Client and Store.Raw; Old is deprecated in godoc.
		"stale Gone",
	}
	if strings.Join(got, "\n") != strings.Join(want, "\n") {
		t.Errorf("problems:\n%s\nwant:\n%s", strings.Join(got, "\n"), strings.Join(want, "\n"))
	}
}

func TestScanCatchesUnaliasedInternalLeaksAndInspectsInternalReexports(t *testing.T) {
	p, files := load(t, "example.com/sdk/pub")
	var got []string
	for _, f := range apiguard.Scan(p, files, module) {
		got = append(got, fmt.Sprintf("%s %s", f.Symbol, f.Foreign))
	}
	want := []string{
		"DirectInternalLeak.H example.com/sdk/internal/priv.Hidden",
		"LeakyReexport.C example.org/lib.Client",
	}
	if strings.Join(got, "\n") != strings.Join(want, "\n") {
		t.Errorf("findings:\n%s\nwant:\n%s", strings.Join(got, "\n"), strings.Join(want, "\n"))
	}
}

func TestParseAllowRejectsMalformedLines(t *testing.T) {
	for _, line := range []string{
		"svc Open hatch",          // no reason
		"svc Open maybe a reason", // unknown kind
	} {
		if _, err := apiguard.ParseAllow(strings.NewReader(line)); err == nil {
			t.Errorf("%q: no error", line)
		}
	}
}
