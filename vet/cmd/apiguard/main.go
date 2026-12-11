// Command apiguard checks that the SDK's public API exposes no third-party
// type except the escape hatches named in an allow file.
//
// Run it from the dx-common-go module root (scripts/apiguard.sh does):
//
//	apiguard -allow api-escape-hatches.txt ./platform/...
//
// It prints every problem and exits 1 when there is one: a foreign type no
// entry covers, an entry marked deprecated whose symbol's godoc does not say
// so, or an entry that matches nothing. With -list it prints every finding
// and the entry that covers it, and exits 0.
package main

import (
	"flag"
	"fmt"
	"os"
	"sort"
	"strings"

	"golang.org/x/tools/go/packages"

	"github.com/datakaveri/dx-common-go/vet/apiguard"
)

func main() {
	allowPath := flag.String("allow", "api-escape-hatches.txt", "allow file")
	module := flag.String("module", "github.com/datakaveri/dx-common-go", "module path; its packages are not foreign")
	list := flag.Bool("list", false, "print every finding with its classification and exit 0")
	flag.Parse()
	patterns := flag.Args()
	if len(patterns) == 0 {
		patterns = []string{"./platform/..."}
	}

	if err := run(*allowPath, *module, *list, patterns); err != nil {
		fmt.Fprintln(os.Stderr, "apiguard:", err)
		os.Exit(1)
	}
}

func run(allowPath, module string, list bool, patterns []string) error {
	f, err := os.Open(allowPath)
	if err != nil {
		return err
	}
	entries, err := apiguard.ParseAllow(f)
	_ = f.Close()
	if err != nil {
		return fmt.Errorf("%s: %w", allowPath, err)
	}

	// Tests are not loaded: a _test.go file is not API.
	cfg := &packages.Config{Mode: packages.NeedName | packages.NeedTypes | packages.NeedSyntax |
		packages.NeedImports | packages.NeedDeps}
	pkgs, err := packages.Load(cfg, patterns...)
	if err != nil {
		return err
	}
	var findings []apiguard.Finding
	broken := false
	for _, p := range pkgs {
		for _, e := range p.Errors {
			fmt.Fprintln(os.Stderr, e)
			broken = true
		}
		if p.Types == nil || isInternal(p.PkgPath) {
			continue
		}
		findings = append(findings, apiguard.Scan(p.Types, p.Syntax, module)...)
	}
	if broken {
		return fmt.Errorf("packages did not load cleanly")
	}

	// Packages load in dependency order; sort so the output is stable.
	sort.Slice(findings, func(i, j int) bool { return findings[i].String() < findings[j].String() })

	problems := apiguard.Check(findings, entries, module)
	if list {
		printList(findings, entries, module)
		return nil
	}
	for _, pr := range problems {
		switch {
		case pr.Finding != nil:
			fmt.Printf("%s.%s: %s\n", pr.Finding.Pkg, pr.Finding.Symbol, pr.Message)
		default:
			fmt.Printf("%s:%d: %s %s: %s\n", allowPath, pr.Entry.Line, pr.Entry.Pkg, pr.Entry.Symbol, pr.Message)
		}
	}
	if len(problems) > 0 {
		return fmt.Errorf("%d problem(s)", len(problems))
	}
	fmt.Printf("apiguard: %d foreign type use(s) in the public API, all named in %s\n", len(findings), allowPath)
	return nil
}

// isInternal skips internal packages: nothing outside the module can import
// them, so their exported names are not API.
func isInternal(path string) bool {
	return strings.HasSuffix(path, "/internal") || strings.Contains(path, "/internal/")
}

func printList(findings []apiguard.Finding, entries []*apiguard.Entry, module string) {
	// Check marks the entries; run it on a copy so -list reports the same
	// classification the gate would.
	problems := apiguard.Check(findings, entries, module)
	unlisted := map[*apiguard.Finding]bool{}
	for _, p := range problems {
		if p.Finding != nil && p.Entry == nil {
			unlisted[p.Finding] = true
		}
	}
	for i := range findings {
		f := &findings[i]
		class := "listed"
		if unlisted[f] {
			class = "UNLISTED"
		} else if f.Deprecated {
			class = "deprecated"
		}
		fmt.Printf("%s\t%s\n", class, f)
	}
}
