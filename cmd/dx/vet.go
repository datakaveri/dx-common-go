package main

import (
	"bytes"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
)

// sdkModule is the module whose vet/ folder holds dxvet.
const sdkModule = "github.com/datakaveri/dx-common-go"

// pseudoVersionCommit matches the trailing 12+ hex commit hash of a Go module
// pseudo-version (e.g. v0.0.0-20261223070000-af7092488123 or
// v0.7.1-0.20261223070000-af7092488123).
var pseudoVersionCommit = regexp.MustCompile(`[.-]\d{14}-([0-9a-f]{12,40})(\+incompatible)?$`)

// cmdVet runs dxvet, built from the SDK checkout or matching published vet
// module version that the service builds against, over the given packages
// (default ./...).
//
// Why not `go tool dxvet`: a tool directive puts the analysis toolchain
// (golang.org/x/tools) into the service's module graph, and minimal version
// selection then raises the service's production dependencies (x/crypto,
// x/net, x/sys) to whatever the tool needs. A linter must not change what
// goes into the service binary.
//
// Local checkout vs module cache:
//   - When dx-common-go resolves to a local folder (replace or go.work) that
//     contains vet/go.mod, dxvet is built directly from <sdkDir>/vet.
//   - When dx-common-go comes from $GOMODCACHE (Go strips nested sub-modules
//     from cached module zips), dxvet is installed into a temporary GOBIN via
//     `go install github.com/datakaveri/dx-common-go/vet/cmd/dxvet@<target>`
//     from a neutral working directory so the caller's go.mod is untouched.
func cmdVet(args []string) error {
	dir, ver, err := sdkInfo()
	if err != nil {
		return err
	}

	bin, err := os.MkdirTemp("", "dxvet-")
	if err != nil {
		return err
	}
	defer os.RemoveAll(bin)
	exe := filepath.Join(bin, "dxvet")

	vetDir := filepath.Join(dir, "vet")
	if _, err := os.Stat(filepath.Join(vetDir, "go.mod")); err == nil {
		// Local checkout: build directly from the sibling vet module.
		build := exec.Command("go", "build", "-o", exe, "./cmd/dxvet")
		build.Dir = vetDir
		build.Env = append(os.Environ(), "GOWORK=off")
		build.Stdout, build.Stderr = os.Stderr, os.Stderr
		if err := build.Run(); err != nil {
			return fmt.Errorf("build dxvet in %s: %w", vetDir, err)
		}
	} else if errors.Is(err, fs.ErrNotExist) {
		target := vetInstallTarget(ver)
		install := exec.Command("go", "install", target) //nolint:gosec // G204: module path + resolved version from go list -m
		install.Dir = bin
		install.Env = append(os.Environ(), "GOWORK=off", "GOBIN="+bin)
		install.Stdout, install.Stderr = os.Stderr, os.Stderr
		if err := install.Run(); err != nil {
			return fmt.Errorf("install %s (ensure vet/%s is published alongside %s): %w", target, ver, sdkModule, err)
		}
	} else {
		return fmt.Errorf("stat %s: %w", vetDir, err)
	}

	if len(args) == 0 {
		args = []string{"./..."}
	}
	// The arguments are the caller's own package patterns and dxvet flags,
	// passed to a binary just built from the SDK: forwarding them is what
	// this command is for.
	run := exec.Command(exe, args...) //nolint:gosec // G702: see above
	run.Stdin, run.Stdout, run.Stderr = os.Stdin, os.Stdout, os.Stderr
	if err := run.Run(); err != nil {
		var exit *exec.ExitError
		if errors.As(err, &exit) {
			// dxvet already printed its findings; pass its status on so CI
			// fails, without a second error line.
			return errExit(exit.ExitCode())
		}
		return err
	}
	return nil
}

// vetInstallTarget computes the `pkg@version` specifier for `go install` when
// dx-common-go was resolved from the module cache. Release tags (e.g. v1.0.0)
// map 1:1 to vet/v1.0.0 (`@v1.0.0`); pseudo-versions extract the underlying
// git commit hash so untagged branch builds resolve cleanly without requiring
// matching base tags on the vet submodule.
func vetInstallTarget(sdkVersion string) string {
	const pkg = sdkModule + "/vet/cmd/dxvet"
	v := strings.TrimSpace(sdkVersion)
	v = strings.TrimSuffix(v, "+dirty")
	if v == "" || v == "(devel)" {
		return pkg + "@latest"
	}
	if m := pseudoVersionCommit.FindStringSubmatch(v); len(m) >= 2 {
		return pkg + "@" + m[1]
	}
	return pkg + "@" + v
}

// sdkInfo returns the folder and resolved module version of dx-common-go as
// the current module sees it (replace, go.work, or the module cache).
func sdkInfo() (dir, version string, err error) {
	var out, errb bytes.Buffer
	cmd := exec.Command("go", "list", "-m", "-f", "{{.Dir}}\t{{.Version}}", sdkModule)
	cmd.Stdout, cmd.Stderr = &out, &errb
	if err := cmd.Run(); err != nil {
		return "", "", fmt.Errorf("locate %s from this module: %v: %s", sdkModule, err, strings.TrimSpace(errb.String()))
	}
	line := strings.TrimRight(out.String(), "\r\n")
	parts := strings.SplitN(line, "\t", 2)
	dir = strings.TrimSpace(parts[0])
	if len(parts) == 2 {
		version = strings.TrimSpace(parts[1])
	}
	if dir == "" {
		return "", "", fmt.Errorf("%s is not downloaded; run go mod download", sdkModule)
	}
	return dir, version, nil
}

// errExit carries a child's exit status up to main without a message.
type errExit int

func (e errExit) Error() string { return fmt.Sprintf("exit status %d", int(e)) }
