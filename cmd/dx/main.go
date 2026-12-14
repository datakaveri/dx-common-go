// Command dx is the CDPG developer CLI: small, additive scaffolding helpers
// that keep every service's migration/sqlc layout identical without hiding
// or generating business logic. Run from a service repo's root.
package main

import (
	"errors"
	"fmt"
	"os"
)

func main() {
	// `dx vet [packages]` and `dx stack [package]` have no subcommand.
	if len(os.Args) >= 2 && os.Args[1] == "vet" {
		exit(cmdVet(os.Args[2:]))
		return
	}
	if len(os.Args) >= 2 && os.Args[1] == "stack" {
		exit(cmdStack(os.Args[2:]))
		return
	}
	if len(os.Args) < 3 {
		usage()
		os.Exit(2)
	}

	group, sub, rest := os.Args[1], os.Args[2], os.Args[3:]

	var err error
	switch {
	case group == "new" && sub == "migration":
		err = cmdNewMigration(rest)
	case group == "sqlc" && sub == "init":
		err = cmdSqlcInit(rest)
	case group == "lint" && sub == "config":
		err = cmdLintConfig(rest)
	default:
		usage()
		os.Exit(2)
	}

	exit(err)
}

// exit ends the process for err: 0 for nil, the child's status for a dxvet
// run that reported findings (it printed them already), 1 otherwise.
func exit(err error) {
	var code errExit
	switch {
	case err == nil:
		return
	case errors.As(err, &code):
		os.Exit(int(code))
	default:
		fmt.Fprintln(os.Stderr, "dx: "+err.Error())
		os.Exit(1)
	}
}

func usage() {
	fmt.Fprintln(os.Stderr, `usage:
  dx new migration <name>   create a timestamped db/migrations/NNNN_<name>.up/.down.sql pair
  dx sqlc init               write a canonical sqlc.yaml + db/sqlc/{schema.sql,queries/}
  dx lint config [-check]    write (or check) .golangci.yml from this SDK's enforcement kit,
                             keeping the service's ratchet block
  dx vet [packages]          run dxvet (the SDK's analyzers) from the SDK checkout this module builds against
  dx stack [main package]    print the service's stack (profile, drivers, start waves) without starting it;
                             runs ./cmd/server (or .) with DX_BOOT_MODE=config-check`)
}
