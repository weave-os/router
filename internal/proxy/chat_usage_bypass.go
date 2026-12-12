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
	c := t.rescue
	c.HoldPrimary()
	c.DispatchPrimaryOnly(ctx, singleUpstreamCall(c.Attempt))
	if !t.preludeBuf.Committed() && usageBypassReroutable(ctx, &t.s.credentials, c.ProxyErr) {
		t.preludeBuf.Discard()
		t.restoreResponsesWriter()
		spans.FinishInferenceSpan(t.inferenceSpan, t.decision, t.decision.Provider, c.WinnerIdx, c.ProxyErr)
		t.proxyErr = c.ProxyErr
		return errBypassRetryable
	}
	if c.ProxyErr != nil && !t.preludeBuf.Committed() {
		c.FlushDeferredErr()
	}
	c.Finish(ctx)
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

func (t *chatTurnDispatch) restoreResponsesWriter() {
	responses, ok := t.w.(*translate.ResponsesWriter)
	if !ok || t.responsesInner == nil {
		return
	}
	responses.WrapInner(func(http.ResponseWriter) http.ResponseWriter { return t.responsesInner })
	responses.ResetAttempt()
	responses.ForgetWithheldHeaders()
	responses.SetFooterText("")
}
