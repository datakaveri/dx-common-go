package main

import (
	"bytes"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
)

// sdkModule is the module whose vet/ folder holds dxvet.
const sdkModule = "github.com/datakaveri/dx-common-go"

// cmdVet runs dxvet, built from the SDK checkout the service builds against,
// over the given packages (default ./...).
//
// Why not `go tool dxvet`: a tool directive puts the analysis toolchain
// (golang.org/x/tools) into the service's module graph, and minimal version
// selection then raises the service's production dependencies (x/crypto,
// x/net, x/sys) to whatever the tool needs. A linter must not change what
// goes into the service binary.
//
// Why build from the SDK folder: the analyzers then always match the SDK the
// service compiles with. `go list -m` resolves the service's own replace (or
// go.work), so a service on dev-next gets dev-next's analyzers.
func cmdVet(args []string) error {
	dir, err := sdkDir()
	if err != nil {
		return err
	}
	vetDir := filepath.Join(dir, "vet")
	if _, err := os.Stat(filepath.Join(vetDir, "go.mod")); errors.Is(err, fs.ErrNotExist) {
		return fmt.Errorf("%s has no vet module: this SDK version predates dxvet, or it comes from the module cache (nested modules are not in it); build against a dx-common-go checkout", dir)
	}

	bin, err := os.MkdirTemp("", "dxvet-")
	if err != nil {
		return err
	}
	defer os.RemoveAll(bin)
	exe := filepath.Join(bin, "dxvet")

	// The vet module is built on its own: GOWORK=off so a workspace of the
	// caller's does not pull the service's modules into the tool build.
	build := exec.Command("go", "build", "-o", exe, "./cmd/dxvet")
	build.Dir = vetDir
	build.Env = append(os.Environ(), "GOWORK=off")
	build.Stdout, build.Stderr = os.Stderr, os.Stderr
	if err := build.Run(); err != nil {
		return fmt.Errorf("build dxvet in %s: %w", vetDir, err)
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

// sdkDir is the folder of the dx-common-go module as the current module
// resolves it (replace, go.work, or the module cache).
func sdkDir() (string, error) {
	var out, errb bytes.Buffer
	cmd := exec.Command("go", "list", "-m", "-f", "{{.Dir}}", sdkModule)
	cmd.Stdout, cmd.Stderr = &out, &errb
	if err := cmd.Run(); err != nil {
		return "", fmt.Errorf("locate %s from this module: %v: %s", sdkModule, err, strings.TrimSpace(errb.String()))
	}
	dir := strings.TrimSpace(out.String())
	if dir == "" {
		return "", fmt.Errorf("%s is not downloaded; run go mod download", sdkModule)
	}
	return dir, nil
}

// errExit carries a child's exit status up to main without a message.
type errExit int

func (e errExit) Error() string { return fmt.Sprintf("exit status %d", int(e)) }
