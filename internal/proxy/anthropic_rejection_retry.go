package proxy

import (
	"context"

	"weave-os/router/internal/dispatch"
	"weave-os/router/internal/providers"
	"weave-os/router/internal/router"
	"weave-os/router/internal/translate"
)

type anthropicRejectionRetry struct {
	opts   translate.EmitOptions
	change string
}

func anthropicRejectionRetryFor(err error, opts translate.EmitOptions) (anthropicRejectionRetry, bool) {
	switch {
	case providers.IsUpstreamOutputConfigFormatRejection(err):
		opts.StripOutputConfigFormat = true
		return anthropicRejectionRetry{opts: opts, change: "without output_config.format"}, true
	case providers.IsUpstreamThinkingBlockSignatureRejection(err) && !opts.StripThinkingHistory:
		opts.StripThinkingHistory = true
		return anthropicRejectionRetry{opts: opts, change: "without thinking history"}, true
	default:
		return anthropicRejectionRetry{}, false
	}
}

func (deps messagesAttemptDeps) retryRejectedAnthropic(ctx context.Context, d router.Decision, p dispatch.Upstream, target router.Decision, targetNotice translate.RouterNotice, attemptOpts translate.EmitOptions, err error) error {
	if err == nil || committed(deps.preludeBuf) {
		return err
	}
	retry, ok := anthropicRejectionRetryFor(err, attemptOpts)
	if !ok {
		return err
	}
	retryPrep, emitErr := deps.env.PrepareAnthropic(deps.request.Header, retry.opts)
	if emitErr != nil {
		deps.log.Error("Failed to re-emit Anthropic body "+retry.change, "err", emitErr)
		return err
	}
	deps.log.Warn("Retrying Anthropic request "+retry.change+" after upstream rejected it", "model", d.Model, "provider", d.Provider)
	if deps.preludeBuf != nil {
		deps.preludeBuf.Discard()
	}
	logUpstreamBody(deps.log, deps.routeRes.SessionKey, target, deps.feats, retryPrep.Body)
	return deps.svc.anthropicNativeAttempt(deps.env, deps.request, retryPrep, deps.sink, deps.preludeBuf, deps.anthropicPrelude, deps.streamCut, targetNotice, deps.setExtractor, deps.setStreamCost)(ctx, d, p)
}
