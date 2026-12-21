package proxy

import (
	"time"

	"weave-os/router/internal/telemetry"
	"weave-os/router/internal/telemetry/turnrecord"
)

func routeUsageSpan(externalID string, p turnrecord.InsertTelemetryParams, warmPrefill int, end time.Time) telemetry.Span {
	attrs := telemetry.NewAttrBuilder(26).
		String("external_id", externalID).
		String("request_id", p.RequestID).
		String("router_user_id", p.RouterUserID).
		String("api_key_id", p.APIKeyID).
		String("client.app", p.ClientApp).
		String("client.session_id", p.SessionID).
		String("client.device_id", p.DeviceID).
		String("requested.model", p.RequestedModel).
		String("decision.model", p.DecisionModel).
		String("decision.provider", p.DecisionProvider).
		String("decision.reason", p.DecisionReason).
		String("routing.turn_type", p.TurnType).
		Int64("usage.input_tokens", int64(p.InputTokens)).
		Int64("usage.output_tokens", int64(p.OutputTokens)).
		String("usage.inference_geo", p.InferenceGeo).
		Int64("cost.baseline_warm_prefill_tokens", int64(warmPrefill)).
		Float64("cost.requested_input_usd", p.RequestedInputCostUSD).
		Float64("cost.requested_output_usd", p.RequestedOutputCostUSD).
		Float64("cost.actual_input_usd", p.ActualInputCostUSD).
		Float64("cost.actual_output_usd", p.ActualOutputCostUSD).
		Int64("latency.total_ms", p.TotalLatencyMs).
		Int64("upstream.status_code", int64(p.UpstreamStatusCode))
	if p.CacheCreationTokens != nil {
		attrs.Int64("usage.cache_creation_input_tokens", int64(*p.CacheCreationTokens))
	}
	if p.CacheCreation1hTokens != nil {
		attrs.Int64("usage.cache_creation_1h_input_tokens", int64(*p.CacheCreation1hTokens))
	}
	if p.CacheReadTokens != nil {
		attrs.Int64("usage.cache_read_input_tokens", int64(*p.CacheReadTokens))
	}
	return telemetry.Span{Name: p.SpanType, Start: p.Timestamp, End: end, Attrs: attrs.Build()}
}
