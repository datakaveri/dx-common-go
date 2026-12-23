package migrate

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"log/slog"

	"github.com/golang-migrate/migrate/v4"
)

// Run applies every pending migration under dir (an embedded directory of
// NNNN_title.up.sql / NNNN_title.down.sql pairs, see doc.go) to cfg.DSN,
// tracked in cfg.TableName. cfg.Mode == ModeNone is a no-op, so callers can
// invoke Run unconditionally from cmd/server/main.go and gate real
// execution purely through config. A nil logger means slog.Default(), the
// platform pipeline once bootstrap has run. ctx carries the correlation for the
// log lines; golang-migrate itself takes no context, so a cancelled ctx does
// not stop a migration that has started.
func Run(ctx context.Context, cfg Config, fsys fs.FS, dir string, logger *slog.Logger) error {
	switch cfg.Mode {
	case ModeNone:
		return nil
	case ModeMigrate:
	default:
		return fmt.Errorf("migrate: unknown schema_mode %q (want %q or %q)", cfg.Mode, ModeMigrate, ModeNone)
	}
	if logger == nil {
		logger = slog.Default()
	}

	m, closeFn, err := open(cfg, fsys, dir)
	if err != nil {
		return err
	}
	defer closeFn()

	if err := m.Up(); err != nil {
		if errors.Is(err, migrate.ErrNoChange) {
			logger.InfoContext(ctx, "no pending migrations", slog.String("table", cfg.TableName))
			return nil
		}
		var dirty migrate.ErrDirty
		if errors.As(err, &dirty) {
			return &DirtyStateError{Version: uint(dirty.Version), Table: cfg.TableName}
		}
		return fmt.Errorf("migrate: up: %w", err)
	}

	version, _, verr := m.Version()
	if verr == nil {
		logger.InfoContext(ctx, "migrations applied", slog.String("table", cfg.TableName), slog.Uint64("version", uint64(version)))
	}
	return nil
}
