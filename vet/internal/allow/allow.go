// Package allow is the suppression directive shared by the dxvet analyzers.
//
// A finding is suppressed by a comment on the reported line, or on the line
// directly above it:
//
//	//dxvet:allow <analyzer> <reason>
//
// The reason is mandatory: an allow directive is a ratchet entry, a known
// exception waiting for its migration, and the reason is what tells the next
// reader why it is still there. A directive without a reason is reported.
//
// A directive that suppresses nothing is reported too. That is what makes the
// list only shrink: when the code under a directive is fixed, the directive
// has to go in the same change, so the exceptions cannot outlive their cause.
package allow

import (
	"go/ast"
	"go/token"
	"strings"

	"golang.org/x/tools/go/analysis"
)

// Prefix starts every directive. Like //go: and //nolint:, there is no space
// after the slashes, so gofmt and godoc treat it as a directive, not prose.
const Prefix = "//dxvet:allow"

// directive is one //dxvet:allow comment that names the running analyzer.
type directive struct {
	pos    token.Pos
	file   string
	line   int
	reason string
	used   bool
}

// Reporter reports an analyzer's findings, honouring the allow directives
// that name it. Create one per pass with New, report through Report, and call
// Finish once the pass has inspected every file.
type Reporter struct {
	pass  *analysis.Pass
	name  string
	byKey map[lineKey]*directive
	all   []*directive
}

type lineKey struct {
	file string
	line int
}

// New collects the directives naming pass.Analyzer from every file in the
// pass, including files the analyzer itself skips (a directive in a test file
// still has to be justified, and still goes stale).
func New(pass *analysis.Pass) *Reporter {
	r := &Reporter{pass: pass, name: pass.Analyzer.Name, byKey: map[lineKey]*directive{}}
	for _, f := range pass.Files {
		for _, cg := range f.Comments {
			for _, c := range cg.List {
				name, reason, ok := parse(c.Text)
				if !ok || name != r.name {
					continue
				}
				p := pass.Fset.Position(c.Slash)
				d := &directive{pos: c.Slash, file: p.Filename, line: p.Line, reason: reason}
				r.byKey[lineKey{p.Filename, p.Line}] = d
				r.all = append(r.all, d)
			}
		}
	}
	return r
}

// parse splits "//dxvet:allow name reason words" into its parts. ok is false
// for any comment that is not an allow directive.
func parse(text string) (name, reason string, ok bool) {
	rest, found := strings.CutPrefix(text, Prefix)
	if !found {
		return "", "", false
	}
	// "//dxvet:allowed" is not the directive; a space must follow the prefix.
	if rest != "" && rest[0] != ' ' && rest[0] != '\t' {
		return "", "", false
	}
	fields := strings.Fields(rest)
	if len(fields) == 0 {
		return "", "", true
	}
	return fields[0], strings.Join(fields[1:], " "), true
}

// Report reports msg at node unless an allow directive for this analyzer sits
// on the node's first line or on the line above it.
func (r *Reporter) Report(node ast.Node, msg string) {
	p := r.pass.Fset.Position(node.Pos())
	for _, line := range []int{p.Line, p.Line - 1} {
		if d, ok := r.byKey[lineKey{p.Filename, line}]; ok {
			d.used = true
			return
		}
	}
	r.pass.Report(analysis.Diagnostic{Pos: node.Pos(), End: node.End(), Message: msg})
}

// Finish reports directives that have no reason, and directives that
// suppressed nothing in this pass.
func (r *Reporter) Finish() {
	for _, d := range r.all {
		switch {
		case d.reason == "":
			r.pass.Reportf(d.pos, "%s %s needs a reason: say why this exception still exists", Prefix, r.name)
		case !d.used:
			r.pass.Reportf(d.pos, "%s %s suppresses nothing here: delete it (the exception list only shrinks)", Prefix, r.name)
		}
	}
}
