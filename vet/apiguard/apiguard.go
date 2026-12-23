// Package apiguard finds third-party types in the SDK's public API.
//
// The SDK promises that a service sees only the standard library and SDK
// types (principle 2: stable API, private internals). A pgx, Redis, Prometheus
// or parser type in an exported signature breaks that promise: every caller
// then imports the library too, and replacing the library becomes a change in
// every service instead of a change inside the SDK.
//
// Some exposure is deliberate. An escape hatch (platform/database/sql/pgx, the
// gRPC registration types) is a named, documented way out; a deprecated symbol
// and the zap bridge have a removal date. Those are listed in an allow file;
// everything else is a finding.
//
// The allow file only shrinks. An entry that matches nothing is reported, so
// an entry cannot outlive the code it excused. An entry marked deprecated must
// point at a symbol whose doc comment says "Deprecated:", so the list and the
// godoc cannot disagree about what is on its way out.
package apiguard

import (
	"bufio"
	"fmt"
	"go/ast"
	"go/types"
	"io"
	"sort"
	"strings"
)

// Finding is one exported symbol whose type mentions a foreign package.
type Finding struct {
	// Pkg is the import path of the package that declares the symbol.
	Pkg string
	// Symbol is the exported name: Func, Type, Type.Method or Type.Field.
	Symbol string
	// Foreign is the foreign type it mentions, as importpath.Name.
	Foreign string
	// Deprecated reports a "Deprecated:" paragraph in the symbol's doc
	// comment, or in its type's for a method or field.
	Deprecated bool
}

func (f Finding) String() string {
	return f.Pkg + "\t" + f.Symbol + "\t" + f.Foreign
}

// Scan lists the foreign types in pkg's exported API. module is the module
// path: its own packages, internal ones included, are not foreign. files are
// pkg's parsed files, read only for doc comments; nil means none are known.
//
// Only direct mentions are reported. A field of an SDK type is checked where
// that type is declared, not again at every use, so each leak is reported
// once, in the package that owns it.
func Scan(pkg *types.Package, files []*ast.File, module string) []Finding {
	docs := docIndex(files)
	s := &scanner{pkg: pkg, module: module, docs: docs}

	scope := pkg.Scope()
	for _, name := range scope.Names() {
		obj := scope.Lookup(name)
		if !obj.Exported() {
			continue
		}
		tn, isType := obj.(*types.TypeName)
		if !isType {
			s.check(name, name, obj.Type())
			continue
		}
		named, ok := types.Unalias(tn.Type()).(*types.Named)
		if !ok {
			s.check(name, name, tn.Type())
			continue
		}
		if tn.IsAlias() && !(s.inModule(named.Obj().Pkg()) && isInternalPkg(named.Obj().Pkg())) {
			// An alias to a third-party type is itself the leak. An exported
			// alias to an internal package of the same module (e.g.
			// queue.Broker = internal/rabbitmq.Broker) gives callers a public
			// SDK name, so we inspect its underlying fields and methods below
			// instead of rejecting the alias itself.
			s.check(name, name, types.Unalias(tn.Type()))
			continue
		}
		s.checkUnderlying(name, named.Underlying())
		for m := range named.Methods() {
			if m.Exported() {
				sym := name + "." + m.Name()
				s.check(sym, name, m.Type())
			}
		}
	}

	sort.Slice(s.out, func(i, j int) bool {
		a, b := s.out[i], s.out[j]
		if a.Pkg != b.Pkg {
			return a.Pkg < b.Pkg
		}
		if a.Symbol != b.Symbol {
			return a.Symbol < b.Symbol
		}
		return a.Foreign < b.Foreign
	})
	return s.out
}

type scanner struct {
	pkg    *types.Package
	module string
	docs   map[string]string
	out    []Finding
}

// checkUnderlying splits a struct or interface into its exported members, so
// a finding names the field or method rather than the whole type.
func (s *scanner) checkUnderlying(typeName string, u types.Type) {
	switch t := u.(type) {
	case *types.Struct:
		for f := range t.Fields() {
			if !f.Exported() {
				continue
			}
			s.check(typeName+"."+f.Name(), typeName, f.Type())
		}
	case *types.Interface:
		for m := range t.ExplicitMethods() {
			if m.Exported() {
				s.check(typeName+"."+m.Name(), typeName, m.Type())
			}
		}
		for e := range t.EmbeddedTypes() {
			s.check(typeName, typeName, e)
		}
	default:
		s.check(typeName, typeName, u)
	}
}

// check records every foreign named type reachable from t without passing
// through another named type of the module.
func (s *scanner) check(symbol, owner string, t types.Type) {
	seen := map[string]bool{}
	var walk func(types.Type)
	walk = func(t types.Type) {
		switch tt := t.(type) {
		case *types.Alias:
			if s.foreign(tt.Obj().Pkg()) {
				s.add(symbol, owner, tt.Obj(), seen)
				return
			}
			// An exported alias declared in a public SDK package is checked at
			// its own declaration (just like *types.Named), so callers using
			// that public alias name do not trigger duplicate or false-internal
			// findings; only its type arguments belong to this signature.
			if tt.Obj().Exported() && s.inModule(tt.Obj().Pkg()) {
				for arg := range tt.TypeArgs().Types() {
					walk(arg)
				}
				return
			}
			walk(types.Unalias(tt))
		case *types.Named:
			if s.foreign(tt.Obj().Pkg()) {
				s.add(symbol, owner, tt.Obj(), seen)
				return
			}
			// An SDK type is checked where it is declared. Its type
			// arguments are part of THIS signature, though.
			for arg := range tt.TypeArgs().Types() {
				walk(arg)
			}
		case *types.Pointer:
			walk(tt.Elem())
		case *types.Slice:
			walk(tt.Elem())
		case *types.Array:
			walk(tt.Elem())
		case *types.Map:
			walk(tt.Key())
			walk(tt.Elem())
		case *types.Chan:
			walk(tt.Elem())
		case *types.Signature:
			for tp := range tt.TypeParams().TypeParams() {
				walk(tp.Constraint())
			}
			for v := range tt.Params().Variables() {
				walk(v.Type())
			}
			for v := range tt.Results().Variables() {
				walk(v.Type())
			}
		case *types.Struct:
			// An anonymous struct in a signature: its exported fields are API.
			for f := range tt.Fields() {
				if f.Exported() {
					walk(f.Type())
				}
			}
		case *types.Interface:
			for m := range tt.Methods() {
				walk(m.Type())
			}
			for e := range tt.EmbeddedTypes() {
				walk(e)
			}
		case *types.Union:
			for term := range tt.Terms() {
				walk(term.Type())
			}
		case *types.TypeParam:
			// Reached through a constraint; the constraint itself is walked
			// from the signature's type parameter list.
		}
	}
	walk(t)
}

func (s *scanner) add(symbol, owner string, obj *types.TypeName, seen map[string]bool) {
	foreign := obj.Pkg().Path() + "." + obj.Name()
	if seen[foreign] {
		return
	}
	seen[foreign] = true
	s.out = append(s.out, Finding{
		Pkg:        s.pkg.Path(),
		Symbol:     symbol,
		Foreign:    foreign,
		Deprecated: isDeprecated(s.docs[symbol]) || isDeprecated(s.docs[owner]),
	})
}

func isInternalPkg(p *types.Package) bool {
	if p == nil {
		return false
	}
	path := p.Path()
	return strings.Contains(path, "/internal/") || strings.HasSuffix(path, "/internal")
}

func (s *scanner) inModule(p *types.Package) bool {
	if p == nil {
		return false
	}
	path := p.Path()
	return path == s.module || strings.HasPrefix(path, s.module+"/")
}

// foreign reports a package outside the standard library and outside the
// module, or an unaliased /internal/ package (which external callers cannot
// import). The standard library is recognised the way the go command does it:
// its import paths have no dot in their first element.
func (s *scanner) foreign(p *types.Package) bool {
	if p == nil {
		return false // universe: error, any, comparable
	}
	if isInternalPkg(p) {
		return true
	}
	if s.inModule(p) {
		return false
	}
	first, _, _ := strings.Cut(p.Path(), "/")
	return strings.Contains(first, ".")
}

// docIndex maps symbol names (Func, Type, Type.Method, Type.Field) to their
// doc comment text.
func docIndex(files []*ast.File) map[string]string {
	docs := map[string]string{}
	for _, f := range files {
		for _, decl := range f.Decls {
			switch d := decl.(type) {
			case *ast.FuncDecl:
				name := d.Name.Name
				if d.Recv != nil && len(d.Recv.List) == 1 {
					if recv := recvName(d.Recv.List[0].Type); recv != "" {
						name = recv + "." + name
					}
				}
				docs[name] = d.Doc.Text()
			case *ast.GenDecl:
				for _, spec := range d.Specs {
					switch sp := spec.(type) {
					case *ast.TypeSpec:
						doc := sp.Doc.Text()
						if doc == "" && len(d.Specs) == 1 {
							doc = d.Doc.Text()
						}
						docs[sp.Name.Name] = doc
						indexMembers(docs, sp)
					case *ast.ValueSpec:
						doc := sp.Doc.Text()
						if doc == "" {
							doc = d.Doc.Text()
						}
						for _, n := range sp.Names {
							docs[n.Name] = doc
						}
					}
				}
			}
		}
	}
	return docs
}

// indexMembers records the doc comments of a struct's fields and an
// interface's methods.
func indexMembers(docs map[string]string, sp *ast.TypeSpec) {
	var fields *ast.FieldList
	switch t := sp.Type.(type) {
	case *ast.StructType:
		fields = t.Fields
	case *ast.InterfaceType:
		fields = t.Methods
	}
	if fields == nil {
		return
	}
	for _, f := range fields.List {
		for _, n := range f.Names {
			docs[sp.Name.Name+"."+n.Name] = f.Doc.Text()
		}
	}
}

// recvName is the receiver's type name: T for T, *T, T[P] and *T[P].
func recvName(e ast.Expr) string {
	for {
		switch t := e.(type) {
		case *ast.StarExpr:
			e = t.X
		case *ast.IndexExpr:
			e = t.X
		case *ast.IndexListExpr:
			e = t.X
		case *ast.Ident:
			return t.Name
		default:
			return ""
		}
	}
}

// isDeprecated follows the godoc convention: a paragraph that starts with
// "Deprecated: ".
func isDeprecated(doc string) bool {
	for _, para := range strings.Split(doc, "\n\n") {
		if strings.HasPrefix(strings.TrimSpace(para), "Deprecated: ") {
			return true
		}
	}
	return false
}

// Kind is why an allow entry is allowed.
type Kind string

const (
	// Hatch is a deliberate, documented escape hatch. It stays.
	Hatch Kind = "hatch"
	// Deprecated is on its way out. Its symbol must say so in its godoc.
	Deprecated Kind = "deprecated"
	// Bridge is a parameter of the zap-to-slog bridge (ADR-16) on a symbol
	// that is itself staying: the symbol is not deprecated, only the zap type
	// in it, which goes when the bridge is deleted (roadmap Phase 5).
	Bridge Kind = "bridge"
)

// Entry is one line of the allow file.
type Entry struct {
	// Pkg is the package path relative to the module root.
	Pkg string
	// Symbol is a symbol name, or "*" for every symbol of the package.
	Symbol string
	Kind   Kind
	// Reason is the rest of the line. Required.
	Reason string
	// Line is the entry's line number in the file, for messages.
	Line int

	used bool
}

// ParseAllow reads an allow file. Each non-blank line that does not start
// with # is:
//
//	<package relative to the module> <symbol or *> <hatch|deprecated|bridge> <reason…>
func ParseAllow(r io.Reader) ([]*Entry, error) {
	var out []*Entry
	sc := bufio.NewScanner(r)
	n := 0
	for sc.Scan() {
		n++
		line := strings.TrimSpace(sc.Text())
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		f := strings.Fields(line)
		if len(f) < 4 {
			return nil, fmt.Errorf("line %d: want <package> <symbol> <hatch|deprecated|bridge> <reason>", n)
		}
		k := Kind(f[2])
		if k != Hatch && k != Deprecated && k != Bridge {
			return nil, fmt.Errorf("line %d: kind %q is not hatch, deprecated or bridge", n, f[2])
		}
		out = append(out, &Entry{
			Pkg: f[0], Symbol: f[1], Kind: k,
			Reason: strings.Join(f[3:], " "), Line: n,
		})
	}
	return out, sc.Err()
}

// Problem is something Check rejects.
type Problem struct {
	Finding *Finding // nil for a stale entry
	Entry   *Entry   // nil for an unlisted finding
	Message string
}

// Check matches findings against the allow entries. It returns every finding
// no entry covers, every deprecated entry whose symbol is not marked
// Deprecated in its godoc, and every entry that matched nothing.
func Check(findings []Finding, entries []*Entry, module string) []Problem {
	var out []Problem
	for i := range findings {
		f := &findings[i]
		rel := strings.TrimPrefix(strings.TrimPrefix(f.Pkg, module), "/")
		e := match(entries, rel, f.Symbol)
		if e == nil {
			out = append(out, Problem{Finding: f,
				Message: "exported API exposes " + f.Foreign + ": hide it behind an SDK type, or list a named escape hatch"})
			continue
		}
		e.used = true
		if e.Kind == Deprecated && !f.Deprecated {
			out = append(out, Problem{Finding: f, Entry: e,
				Message: "listed as deprecated, but its doc comment has no \"Deprecated:\" paragraph"})
		}
	}
	for _, e := range entries {
		if !e.used {
			out = append(out, Problem{Entry: e,
				Message: "allow entry matches nothing: delete it (the list only shrinks)"})
		}
	}
	return out
}

// match finds the entry for a symbol. An exact symbol beats "*", and a type's
// entry covers its methods and fields (Type covers Type.Method).
func match(entries []*Entry, pkg, symbol string) *Entry {
	var wildcard, owner *Entry
	typeName, _, _ := strings.Cut(symbol, ".")
	for _, e := range entries {
		if e.Pkg != pkg {
			continue
		}
		switch e.Symbol {
		case symbol:
			return e
		case "*":
			wildcard = e
		case typeName:
			owner = e
		}
	}
	if owner != nil {
		return owner
	}
	return wildcard
}
