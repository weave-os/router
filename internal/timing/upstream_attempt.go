package timing

import (
	"context"
	"time"
)

type UpstreamAttempt struct {
	*Timing
	path    *CriticalPath
	started time.Time
	headers time.Time
	output  time.Time
}

func BeginUpstream(ctx context.Context) *UpstreamAttempt {
	attempt := &UpstreamAttempt{Timing: TimingFrom(ctx), path: PathFrom(ctx)}
	attempt.StampUpstreamRequest()
	if attempt.Tracing() {
		attempt.started = attempt.path.now()
		attempt.path.dispatch(attempt.started)
	}
	return attempt
}

func (a *UpstreamAttempt) Tracing() bool { return a.path != nil }

func (a *UpstreamAttempt) StampUpstreamHeaders() {
	a.Timing.StampUpstreamHeaders()
	if a.Tracing() {
		a.headers = a.path.now()
	}
}

func (a *UpstreamAttempt) MarkSemanticOutput() {
	if a.Tracing() && a.output.IsZero() {
		a.output = a.path.now()
		a.path.output(a.output)
	}
}

func (a *UpstreamAttempt) End() {
	if !a.Tracing() {
		return
	}
	end := a.path.now()
	if a.headers.IsZero() {
		a.path.record(Transport, a.started, end)
		return
	}
	a.path.record(Transport, a.started, a.headers)
	if a.output.IsZero() {
		a.path.record(UpstreamBody, a.headers, end)
		return
	}
	a.path.record(AwaitOutput, a.headers, a.output)
	a.path.record(Streaming, a.output, end)
}
