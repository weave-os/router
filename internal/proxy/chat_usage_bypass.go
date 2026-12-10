package proxy

import (
	"context"
	"net/http"

	"weave-os/router/internal/dispatch"
	"weave-os/router/internal/router"
	"weave-os/router/internal/telemetry/spans"
	"weave-os/router/internal/translate"
)

func (t *chatTurnDispatch) dispatchUsageBypass(ctx context.Context) error {
	t.rescue.Attempt = singleUpstreamCall(t.rescue.Attempt)
	t.rescue.HoldPrimary()
	t.rescue.DispatchPrimaryAttempt(ctx, true)
	if !t.preludeBuf.Committed() && usageBypassReroutable(ctx, &t.s.credentials, t.rescue.ProxyErr) {
		t.preludeBuf.Discard()
		t.restoreResponsesInner()
		spans.FinishInferenceSpan(t.inferenceSpan, t.decision, t.decision.Provider, t.rescue.WinnerIdx, t.rescue.ProxyErr)
		return errBypassRetryable
	}
	if t.rescue.ProxyErr != nil && !t.preludeBuf.Committed() {
		t.rescue.FlushDeferredErr()
	}
	t.rescue.Finish(ctx)
	return nil
}

func singleUpstreamCall(attempt dispatch.UpstreamAttempt) dispatch.UpstreamAttempt {
	return func(ctx context.Context, decision router.Decision, upstream dispatch.Upstream) error {
		if err := attempt(ctx, decision, upstream); err != nil {
			return dispatch.Abort{Err: err}
		}
		return nil
	}
}

func (t *chatTurnDispatch) holdResponsesInner() {
	if responses, ok := t.w.(*translate.ResponsesWriter); ok && t.usageBypass {
		responses.WrapInner(func(inner http.ResponseWriter) http.ResponseWriter {
			t.responsesInner = inner
			return inner
		})
	}
}

func (t *chatTurnDispatch) restoreResponsesInner() {
	if responses, ok := t.w.(*translate.ResponsesWriter); ok && t.responsesInner != nil {
		responses.WrapInner(func(http.ResponseWriter) http.ResponseWriter { return t.responsesInner })
	}
}
