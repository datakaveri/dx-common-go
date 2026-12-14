// Package migrate is the old import path of the SDK's migration runner, which
// now lives in platform/database/migrate. Every name here forwards to it (types
// are aliases), so existing callers build unchanged; the one difference is the
// logger, which the new package takes as *slog.Logger.
//
// New code: platform/database/migrate, or bootstrap's Spec.Migrations, which
// runs it at boot.
//
// This path is removed in roadmap Phase 6, after every service has moved off it.
package migrate

import (
	"context"
	"io/fs"

	"go.uber.org/zap"

	"github.com/datakaveri/dx-common-go/internal/logging"
	dxmigrate "github.com/datakaveri/dx-common-go/platform/database/migrate"
)

// Modes for Config.Mode.
const (
	ModeNone    = dxmigrate.ModeNone
	ModeMigrate = dxmigrate.ModeMigrate
)

type (
	// Config is platform/database/migrate.Config.
	Config = dxmigrate.Config
	// DirtyStateError is platform/database/migrate.DirtyStateError.
	DirtyStateError = dxmigrate.DirtyStateError
)

// Run applies every pending migration; see platform/database/migrate.Run. A nil
// logger logs to the platform pipeline.
func Run(cfg Config, fsys fs.FS, dir string, logger *zap.Logger) error {
	return dxmigrate.Run(context.Background(), cfg, fsys, dir, logging.ToSlog(logger))
}

// Status reports the applied version; see platform/database/migrate.Status.
func Status(cfg Config, fsys fs.FS, dir string) (version uint, dirty bool, err error) {
	return dxmigrate.Status(cfg, fsys, dir)
}
