package log_test

import (
	"context"
	"errors"
	"log/slog"
	"os"

	perrors "github.com/datakaveri/dx-common-go/platform/errors"
	dxlog "github.com/datakaveri/dx-common-go/platform/observability/log"
)

// A service never calls New itself: bootstrap does, after loading config, and
// passes the result as App.Logger. A binary outside bootstrap builds it the
// same way.
func ExampleNew() {
	logger, err := dxlog.New(dxlog.Config{
		Level:   "info",
		Format:  dxlog.FormatJSON,
		Service: "dx-example-go",
		Version: "1.4.0",
	})
	if err != nil {
		// The only error is an unknown level: a config mistake worth stopping for.
		os.Exit(1)
	}
	logger.InfoContext(context.Background(), "service started", slog.String("addr", ":8080"))
	// {"ts":"…","level":"info","caller":"server/main.go:31","msg":"service started",
	//  "service":"dx-example-go","version":"1.4.0","addr":":8080"}
}

// Err is the one way to log an error. Facts in the error's chain become their
// own fields.
func ExampleErr() {
	logger := slog.New(slog.DiscardHandler) // stands in for App.Logger
	ctx := context.Background()

	err := perrors.Dependency("dx-user", "dx-user-go:9090", errors.New("connection refused"))
	logger.WarnContext(ctx, "owner lookup failed", slog.String("item_id", "i-7"), dxlog.Err(err))
	// … "msg":"owner lookup failed","item_id":"i-7",
	//   "error":"dx-user: connection refused","dependency":"dx-user","target":"dx-user-go:9090"
}

// With is for boundary code: whatever it puts on the context is written on
// every line logged with that context, so code further down never threads ids
// through its log calls.
func ExampleWith() {
	logger := slog.New(slog.DiscardHandler) // stands in for App.Logger

	ctx := dxlog.With(context.Background(), slog.String("job", "vm-session-sweep"))
	logger.InfoContext(ctx, "sweep finished", slog.Int("expired", 3))
	// … "msg":"sweep finished","job":"vm-session-sweep","expired":3
}
