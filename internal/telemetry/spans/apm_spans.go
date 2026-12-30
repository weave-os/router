package spans

import (
	"context"

	"weave-os/router/internal/observability"
	"weave-os/router/internal/providers"
	"weave-os/router/internal/router"
	"weave-os/router/internal/timing"

	"go.opentelemetry.io/otel"
	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/codes"
	"go.opentelemetry.io/otel/trace"
)

const proxyTracerName = "weave-os/router/internal/proxy"

var FlowTracer = otel.Tracer(proxyTracerName)

func StartRoutingSpan(ctx context.Context, strategy router.Strategy, req router.Request) (context.Context, trace.Span) {
	ctx = observability.WithClientSessionID(ctx, req.ClientSessionID)
	spanCtx, span := FlowTracer.Start(ctx, "router.routing",
		trace.WithAttributes(
			attribute.String("client.session_id", req.ClientSessionID),
			attribute.String("requested.model", req.RequestedModel),
			attribute.Int("request.estimated_input_tokens", req.EstimatedInputTokens),
			attribute.Bool("request.has_tools", req.HasTools),
			attribute.String("router.strategy", string(strategy)),
		),
	)
	return spanCtx, Measured(ctx, span, timing.Selection)
}

func FinishRoutingSpan(span trace.Span, decision router.Decision, err error) {
	span.SetAttributes(
		attribute.String("decision.model", decision.Model),
		attribute.String("decision.provider", decision.Provider),
		attribute.String("decision.reason", decision.Reason),
	)
	finishFlowSpan(span, err)
}

func StartInferenceSpan(ctx context.Context, decision router.Decision, clientSessionID string) (context.Context, trace.Span) {
	ctx = observability.WithClientSessionID(ctx, clientSessionID)
	return FlowTracer.Start(ctx, "router.inference",
		trace.WithAttributes(
			attribute.String("client.session_id", clientSessionID),
			attribute.String("decision.model", decision.Model),
			attribute.String("decision.provider", decision.Provider),
			attribute.String("decision.reason", decision.Reason),
		),
	)
}

func FinishInferenceSpan(span trace.Span, decision router.Decision, provider string, attempt int, err error) {
	span.SetAttributes(
		attribute.String("served.model", decision.Model),
		attribute.String("served.provider", provider),
	)
	if attempt >= 0 {
		span.SetAttributes(attribute.Int("upstream.binding_index", attempt))
	}
	if status := providers.UpstreamStatus(err); status != 0 {
		span.SetAttributes(attribute.Int("upstream.status_code", status))
	}
	finishFlowSpan(span, err)
}

func finishFlowSpan(span trace.Span, err error) {
	if err != nil {
		span.RecordError(err)
		span.SetStatus(codes.Error, err.Error())
	} else {
		span.SetStatus(codes.Ok, "")
	}
	span.End()
}

func RestoreParentSpan(ctx, parent context.Context) context.Context {
	return trace.ContextWithSpan(ctx, trace.SpanFromContext(parent))
}
