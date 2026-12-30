package spans

import (
	"context"

	"weave-os/router/internal/timing"

	"go.opentelemetry.io/otel/trace"
)

type measuredSpan struct {
	trace.Span
	stage timing.StageTimer
}

func Measured(ctx context.Context, span trace.Span, stage timing.Stage) trace.Span {
	return &measuredSpan{Span: span, stage: timing.PathFrom(ctx).Start(stage)}
}

func (s *measuredSpan) End(options ...trace.SpanEndOption) {
	s.stage.End()
	s.Span.End(options...)
}
