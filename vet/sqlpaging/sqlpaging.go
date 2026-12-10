// Package sqlpaging reports SQL paging written by hand in Go strings.
//
// One way to page: a request's page and size are parsed into a
// paging.Request, and the query takes it through dxsql's Query.Paged (or
// Query.Keyset for deep lists), which returns the page with its
// paginationInfo. Hand-written LIMIT/OFFSET lets each service choose its own
// clamps, defaults and off-by-one rules for the paginationInfo every client
// parses; paging.Request decides them in one place.
//
// What is reported is a Go string literal that pages a SQL query:
//
//   - LIMIT or OFFSET followed by a bind parameter or a format verb
//     ("LIMIT $2 OFFSET $3", "LIMIT $%d", "LIMIT ?", "OFFSET @off"), or
//   - a literal ending in LIMIT or OFFSET that is joined to a value with +
//     (`" LIMIT " + strconv.Itoa(n)`).
//
// A literal LIMIT (`LIMIT 1`) is not paging and is not reported. To keep
// prose such as fmt.Errorf("over the limit %d") out of it, the keyword must
// be upper case, or the literal must also contain SELECT. Test files and
// generated files (sqlc output) are skipped.
package sqlpaging

import (
	"errors"
	"go/ast"
	"go/token"
	"regexp"
	"strconv"
	"strings"

	"golang.org/x/tools/go/analysis"
	"golang.org/x/tools/go/analysis/passes/inspect"
	"golang.org/x/tools/go/ast/inspector"

	"github.com/datakaveri/dx-common-go/vet/internal/allow"
)

// Analyzer is the sqlpaging check.
var Analyzer = &analysis.Analyzer{
	Name:     "sqlpaging",
	Doc:      "reports hand-written SQL LIMIT/OFFSET paging; page with dxsql Query.Paged(ctx, paging.Request) or Query.Keyset",
	URL:      "https://datakaveri.github.io/dx-common-go-docs/next/enforcement-kit#sqlpaging",
	Requires: []*analysis.Analyzer{inspect.Analyzer},
	Run:      run,
}

const message = "hand-written SQL paging: page with dxsql Query.Paged(ctx, paging.Request), or Query.Keyset for deep lists (one way to page)"

var (
	// The keyword followed by something that is filled in at run time: a
	// Postgres $n, a format verb (%d, %v, $%d), a ? or a named @param / :param.
	// (?i) is applied separately so the upper-case rule can be checked.
	placeholder = regexp.MustCompile(`(?i)\b(LIMIT|OFFSET)\s+(\$\d+|\$?%[dvs]|\?|[@:][A-Za-z_]\w*)`)
	// The keyword as the last word of a literal that is concatenated with a
	// value: " LIMIT " + strconv.Itoa(n).
	trailing = regexp.MustCompile(`(?i)\b(LIMIT|OFFSET)\s*$`)
	selectKw = regexp.MustCompile(`(?i)\bSELECT\b`)
)

func run(pass *analysis.Pass) (any, error) {
	ins, ok := pass.ResultOf[inspect.Analyzer].(*inspector.Inspector)
	if !ok {
		return nil, errors.New("inspect analyzer result missing")
	}
	rep := allow.New(pass)

	skip := skippedFiles(pass)

	// Literals that are the left operand of a +, so the trailing-keyword form
	// is only matched where a value is actually appended.
	concatLeft := map[*ast.BasicLit]bool{}
	ins.Preorder([]ast.Node{(*ast.BinaryExpr)(nil)}, func(n ast.Node) {
		be, ok := n.(*ast.BinaryExpr)
		if !ok {
			return
		}
		if be.Op != token.ADD {
			return
		}
		if lit := rightmostLiteral(be.X); lit != nil {
			concatLeft[lit] = true
		}
	})

	ins.Preorder([]ast.Node{(*ast.BasicLit)(nil)}, func(n ast.Node) {
		lit, ok := n.(*ast.BasicLit)
		if !ok {
			return
		}
		if lit.Kind != token.STRING || skip[pass.Fset.File(lit.Pos())] {
			return
		}
		s, err := strconv.Unquote(lit.Value)
		if err != nil {
			return
		}
		if pages(s, concatLeft[lit]) {
			rep.Report(lit, message)
		}
	})

	rep.Finish()
	return nil, nil
}

// pages reports whether string s, a Go literal, pages a SQL query.
func pages(s string, concatenated bool) bool {
	isSQL := selectKw.MatchString(s)
	for _, m := range placeholder.FindAllStringSubmatch(s, -1) {
		if isSQL || isUpper(m[1]) {
			return true
		}
	}
	if concatenated {
		if m := trailing.FindStringSubmatch(s); m != nil && (isSQL || isUpper(m[1])) {
			return true
		}
	}
	return false
}

func isUpper(s string) bool { return s == strings.ToUpper(s) }

// rightmostLiteral returns the string literal at the right end of x, so that
// in `a + " LIMIT " + n` the literal " LIMIT " (the left operand of the
// outer +) is found inside the inner a + " LIMIT ".
func rightmostLiteral(x ast.Expr) *ast.BasicLit {
	for {
		switch e := x.(type) {
		case *ast.BasicLit:
			return e
		case *ast.ParenExpr:
			x = e.X
		case *ast.BinaryExpr:
			if e.Op != token.ADD {
				return nil
			}
			x = e.Y
		default:
			return nil
		}
	}
}

// skippedFiles returns the test and generated files of the pass. Tests build
// fixtures however they like, and generated code (sqlc) is not written by the
// service author.
func skippedFiles(pass *analysis.Pass) map[*token.File]bool {
	skip := map[*token.File]bool{}
	for _, f := range pass.Files {
		tf := pass.Fset.File(f.Pos())
		if strings.HasSuffix(tf.Name(), "_test.go") || ast.IsGenerated(f) {
			skip[tf] = true
		}
	}
	return skip
}
