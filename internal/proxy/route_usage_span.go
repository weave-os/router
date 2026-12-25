package proxy

import (
	"time"

	"weave-os/router/internal/telemetry"
	"weave-os/router/internal/telemetry/turnrecord"
)

func routeUsageSpan(externalID string, params turnrecord.InsertTelemetryParams, fields turnrecord.RouteUsageSpanFields, end time.Time) telemetry.Span {
	attrs := telemetry.NewAttrBuilder(26).
		String("external_id", externalID).
		String("request_id", params.RequestID).
		String("router_user_id", params.RouterUserID).
		String("api_key_id", params.APIKeyID).
		String("client.app", params.ClientApp).
		String("client.session_id", params.SessionID).
		String("client.device_id", params.DeviceID).
		String("requested.model", params.RequestedModel).
		String("decision.model", params.DecisionModel).
		String("decision.provider", params.DecisionProvider).
		String("decision.reason", params.DecisionReason).
		String("routing.turn_type", params.TurnType).
		Int64("usage.input_tokens", int64(params.InputTokens)).
		Int64("usage.output_tokens", int64(params.OutputTokens)).
		String("usage.inference_geo", params.InferenceGeo).
		Int64("cost.baseline_warm_prefill_tokens", int64(fields.WarmPrefill)).
		Float64("cost.requested_input_usd", params.RequestedInputCostUSD).
		Float64("cost.requested_output_usd", params.RequestedOutputCostUSD).
		Float64("cost.actual_input_usd", params.ActualInputCostUSD).
		Float64("cost.actual_output_usd", params.ActualOutputCostUSD).
		Int64("latency.total_ms", params.TotalLatencyMs).
		Int64("upstream.status_code", int64(params.UpstreamStatusCode))
	if params.EffortSource == turnrecord.EffortSourceGatewayReport {
		attrs.String("routing.gateway_applied_effort", params.EffortSent)
	} else if fields.RecommendedEffort != "" {
		attrs.String("routing.gateway_recommended_effort", fields.RecommendedEffort)
	}
	if params.CacheCreationTokens != nil {
		attrs.Int64("usage.cache_creation_input_tokens", int64(*params.CacheCreationTokens))
	}
	if params.CacheCreation1hTokens != nil {
		attrs.Int64("usage.cache_creation_1h_input_tokens", int64(*params.CacheCreation1hTokens))
	}
	if params.CacheReadTokens != nil {
		attrs.Int64("usage.cache_read_input_tokens", int64(*params.CacheReadTokens))
	}
	return telemetry.Span{Name: params.SpanType, Start: params.Timestamp, End: end, Attrs: attrs.Build()}
}
