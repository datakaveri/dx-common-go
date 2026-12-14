package client

import (
	"context"
	"log/slog"
	"time"

	"go.uber.org/zap"

	"github.com/datakaveri/dx-common-go/internal/logging"
	"github.com/datakaveri/dx-common-go/platform/authz/decision"
	dxlog "github.com/datakaveri/dx-common-go/platform/observability/log"
)

// Shadow runs an AuthZEN evaluation ALONGSIDE the legacy decision and reports
// divergence, without ever affecting the enforced request. It is the Stage-B
// migration-safety mechanism (plan §12.3): the legacy path stays authoritative
// while AuthZEN is proven to match on every relationship-only golden case before
// enforcement moves.
//
// Compare runs on a background context so a slow or failing PDP cannot add
// latency to, or fail, the request the PEP is actually serving.
type Shadow struct {
	eval    Evaluator
	timeout time.Duration
	onDiff  func(ShadowResult)
	log     *slog.Logger
}

// ShadowResult is one comparison outcome.
type ShadowResult struct {
	Legacy   bool
	AuthZEN  bool
	Diverged bool
	// Err is set when the AuthZEN evaluation itself failed (counted as a
	// divergence to be investigated, never as an allow).
	Err        error
	ReasonCode decision.ReasonCode
}

// NewShadow builds a shadow comparator. onDiff (may be nil) is called for every
// comparison — wire it to a metric/counter. timeout<=0 defaults to 2s.
//
// Pass a nil log: divergences then go to the platform logger that bootstrap
// installs (slog.Default). The parameter is still a *zap.Logger so existing
// callers keep compiling; a non-nil one is used through the bridge. The
// parameter is removed in roadmap Phase 5, with the bridge (listed as a
// bridge entry in api-escape-hatches.txt).
func NewShadow(eval Evaluator, timeout time.Duration, log *zap.Logger, onDiff func(ShadowResult)) *Shadow {
	if timeout <= 0 {
		timeout = 2 * time.Second
	}
	return &Shadow{eval: eval, timeout: timeout, onDiff: onDiff, log: logging.ToSlog(log)}
}

// Compare launches a background AuthZEN evaluation and compares it to the legacy
// decision. It returns immediately; the caller's enforced path is unaffected.
func (s *Shadow) Compare(legacy bool, req decision.EvaluationRequest) {
	if s == nil || s.eval == nil {
		return
	}
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), s.timeout)
		defer cancel()
		res := ShadowResult{Legacy: legacy}
		resp, err := s.eval.Evaluate(ctx, req)
		if err != nil {
			// A failed shadow evaluation is a divergence to investigate, never a
			// silent match. It does NOT fail the request — that already used the
			// legacy result.
			res.Err = err
			res.Diverged = true
			s.log.WarnContext(ctx, "authzen shadow evaluation failed",
				slog.Bool("legacy_allow", legacy), dxlog.Err(err))
			s.emit(res)
			return
		}
		res.AuthZEN = resp.Allowed()
		if dx := resp.DXContext(); dx != nil {
			res.ReasonCode = dx.ReasonCode
		}
		res.Diverged = res.AuthZEN != res.Legacy
		if res.Diverged {
			s.log.WarnContext(ctx, "authzen shadow divergence",
				slog.Bool("legacy_allow", res.Legacy),
				slog.Bool("authzen_allow", res.AuthZEN),
				slog.String("reason_code", string(res.ReasonCode)),
				slog.String("subject", req.Subject.ID),
				slog.String("action", req.Action.Name),
				slog.String("resource", req.Resource.Type+":"+req.Resource.ID))
		}
		s.emit(res)
	}()
}

func (s *Shadow) emit(r ShadowResult) {
	if s.onDiff != nil {
		s.onDiff(r)
	}
}
