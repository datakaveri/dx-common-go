package main

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
)

// cmdStack prints the stack a service would run: its profile and, for each
// kind, the driver, who chose it (profile or config), its start wave and the
// other drivers on offer. Run from the service's root:
//
//	dx stack                  # the main package is ./cmd/server, or .
//	dx stack ./cmd/worker     # another main package
//	STACK_CACHE=memory dx stack
//
// It runs the service's own main with DX_BOOT_MODE=config-check, which
// resolves the stack and validates every enabled settings block without
// dialling a backend or binding a port.
//
// Why run the service instead of reading config.yaml: the profile is chosen
// in Go code (bootstrap.Spec.Profile), and a project's own profile can add
// drivers and kinds that only its binary knows. The service's build is the
// only complete answer, and it is the same answer config-check gives in a
// deployment.
func cmdStack(args []string) error {
	if len(args) > 1 || (len(args) == 1 && strings.HasPrefix(args[0], "-")) {
		return errors.New("usage: dx stack [main package]")
	}
	pkg := ""
	if len(args) == 1 {
		pkg = args[0]
	}
	return printStack(".", pkg, os.Stdout)
}

// printStack runs the main package pkg (empty: mainPackage's choice) of the
// module in dir in config-check mode and writes what it reports to w.
//
// A service without a profile reports no stack; printStack then says so,
// because "nothing printed" would read as "nothing runs" when in fact
// bootstrap.Deps opens that service's dependencies.
func printStack(dir, pkg string, w io.Writer) error {
	if pkg == "" {
		pkg = mainPackage(dir)
	}
	var out bytes.Buffer
	// The package is the caller's own main, run the way `go run` always runs
	// it: starting it in config-check mode is what this command is for.
	cmd := exec.Command("go", "run", pkg) //nolint:gosec // G204: see above
	cmd.Dir = dir
	// Appended last, so it wins over a DX_BOOT_MODE already in the caller's
	// environment; STACK_<KIND> and every other variable pass through.
	cmd.Env = append(os.Environ(), "DX_BOOT_MODE=config-check")
	cmd.Stdout, cmd.Stderr = &out, &out
	runErr := cmd.Run()

	if _, err := w.Write(out.Bytes()); err != nil {
		return err
	}
	if runErr != nil {
		var exit *exec.ExitError
		if errors.As(runErr, &exit) {
			// The build or the config check failed and said why above.
			return errExit(exit.ExitCode())
		}
		return runErr
	}
	if !hasStack(out.String()) {
		_, err := fmt.Fprintf(w, "\n%s declares no profile, so it does not use the stack: bootstrap.Deps opens its "+
			"dependencies. Set Profile in its bootstrap.Spec (profile.Plain(), profile.DX() or your own) to use it.\n", pkg)
		return err
	}
	return nil
}

// mainPackage is ./cmd/server when dir has it (the services' layout), else
// the module root.
func mainPackage(dir string) string {
	if fi, err := os.Stat(filepath.Join(dir, "cmd", "server")); err == nil && fi.IsDir() {
		return "./cmd/server"
	}
	return "."
}

// hasStack reports whether config-check printed a stack. The listing starts
// with "profile <name>" (stack.Plan.String), and nothing else config-check
// prints starts that way.
func hasStack(out string) bool {
	for line := range strings.Lines(out) {
		if strings.HasPrefix(line, "profile ") {
			return true
		}
	}
	return false
}
