package proxy_test

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	anthropicapi "weave-os/router/internal/api/anthropic"
	"weave-os/router/internal/auth"
	"weave-os/router/internal/dispatch"
	"weave-os/router/internal/flags"
	"weave-os/router/internal/providers"
	"weave-os/router/internal/proxy"
	"weave-os/router/internal/requestcontext"
	"weave-os/router/internal/router"
	"weave-os/router/internal/router/hmm"
	"weave-os/router/internal/router/sessionpin"
	"weave-os/router/internal/telemetry"
	"weave-os/router/internal/telemetry/turnrecord"
)

type captureSpanEmitter struct {
	mu    sync.Mutex
	spans []telemetry.Span
}

func (e *captureSpanEmitter) NewRecorder() telemetry.Recorder {
	return &captureSpanRecorder{emitter: e}
}

func (e *captureSpanEmitter) NewUsageExtractor(w http.ResponseWriter, _ string) (*telemetry.UsageExtractor, http.ResponseWriter) {
	return nil, w
}

func (e *captureSpanEmitter) spansByName(name string) []telemetry.Span {
	e.mu.Lock()
	defer e.mu.Unlock()
	var out []telemetry.Span
	for _, sp := range e.spans {
		if sp.Name == name {
			out = append(out, sp)
		}
	}
	return out
}

type captureSpanRecorder struct {
	emitter *captureSpanEmitter
	pending []telemetry.Span
}

func (r *captureSpanRecorder) Record(sp telemetry.Span) {
	r.pending = append(r.pending, sp)
}

func (r *captureSpanRecorder) RecordLog(telemetry.LogRecord) {}

func (r *captureSpanRecorder) Flush() {
	r.emitter.mu.Lock()
	defer r.emitter.mu.Unlock()
	r.emitter.spans = append(r.emitter.spans, r.pending...)
	r.pending = nil
}

func spanStringAttr(sp telemetry.Span, key string) string {
	for _, attr := range sp.Attrs {
		if attr.Key == key && attr.Value.Kind() == "string" {
			return attr.Value.GetStringValue()
		}
	}
	return ""
}

func newObservabilityRouteSvc(fr *fakeRouter, store sessionpin.Store, emitter telemetry.Emitter, repo turnrecord.TelemetryRepository) *proxy.Service {
	return proxy.WithStrategyPorts(proxy.NewService(
		fr,
		dispatch.NewClients(map[string]providers.Client{
			providers.ProviderAnthropic: &fakeProvider{},
			providers.ProviderOpenAI:    &fakeProvider{},
		}),
		emitter,
		store,
		false,
		providers.ProviderAnthropic,
		"claude-haiku-4-5",
		repo,
	), hmm.ServingPorts()).WithPiHandoffSecret(routeUsageTestSecret)
}

type dedupCaptureTelemetry struct {
	*captureTelemetry
	seen map[string]struct{}
}

func newDedupCaptureTelemetry() *dedupCaptureTelemetry {
	return &dedupCaptureTelemetry{
		captureTelemetry: newCaptureTelemetry(),
		seen:             make(map[string]struct{}),
	}
}

func (d *dedupCaptureTelemetry) InsertRequestTelemetry(ctx context.Context, p turnrecord.InsertTelemetryParams) error {
	key := p.InstallationID + "|" + p.RequestID + "|" + p.SpanType
	d.mu.Lock()
	if _, exists := d.seen[key]; exists {
		d.mu.Unlock()
		return nil
	}
	d.seen[key] = struct{}{}
	d.mu.Unlock()
	return d.captureTelemetry.InsertRequestTelemetry(ctx, p)
}

func TestRouteObservability_GatewayAppliedEffort(t *testing.T) {
	for name, tc := range map[string]struct{ body, want string }{
		"override":            {`{"model":"claude-sonnet-5-5","applied_effort":"medium","usage":{"output_tokens":5}}`, "medium"},
		"fallback":            {`{"model":"claude-opus-5-5","applied_effort":"xhigh","usage":{"output_tokens":5}}`, "xhigh"},
		"chat tool turn":      {`{"model":"gpt-5.6-sol","served_by":"openai","applied_effort":"none","usage":{"completion_tokens":5}}`, "none"},
		"responses":           {`{"model":"gpt-5","object":"response","applied_effort":"minimal","usage":{"output_tokens":5}}`, "minimal"},
		"always on":           {`{"model":"gpt-6.2-sol","applied_effort":"none","usage":{"output_tokens":5}}`, ""},
		"unsupported minimal": {`{"model":"gpt-5.6-sol","applied_effort":"minimal","usage":{"output_tokens":5}}`, ""},
		"messages none":       {`{"model":"claude-sonnet-5-5","applied_effort":"none","usage":{"output_tokens":5}}`, ""},
		"messages minimal":    {`{"model":"claude-sonnet-5-5","applied_effort":"minimal","usage":{"output_tokens":5}}`, ""},
		"null effort":         {`{"model":"claude-sonnet-5-5","applied_effort":null,"usage":{"output_tokens":5}}`, ""},
		"empty effort":        {`{"model":"claude-sonnet-5-5","applied_effort":"","usage":{"output_tokens":5}}`, ""},
		"fallback omitted":    {`{"model":"claude-opus-5-5","usage":{"output_tokens":5}}`, ""},
		"rejected model":      {`{"model":"unrecognized","usage":{"output_tokens":5}}`, ""},
		"rejected provider":   {`{"model":"claude-sonnet-5-5","served_by":"unknown","usage":{"output_tokens":5}}`, ""},
		"malformed provider":  {`{"model":"claude-sonnet-5-5","served_by":42,"usage":{"output_tokens":5}}`, ""},
		"provider null":       {`{"model":"claude-sonnet-5-5","served_by":null,"usage":{"output_tokens":5}}`, ""},
		"provider blank":      {`{"model":"claude-sonnet-5-5","served_by":" ","usage":{"output_tokens":5}}`, ""},
		"unknown model":       {`{"model":"unrecognized","applied_effort":"medium","usage":{"output_tokens":5}}`, ""},
		"wrong provider":      {`{"model":"claude-sonnet-5-5","served_by":"unknown","applied_effort":"medium","usage":{"output_tokens":5}}`, ""},
		"provider type":       {`{"model":"claude-sonnet-5-5","served_by":42,"applied_effort":"medium","usage":{"output_tokens":5}}`, ""},
		"null provider":       {`{"model":"claude-sonnet-5-5","served_by":null,"applied_effort":"medium","usage":{"output_tokens":5}}`, ""},
		"blank provider":      {`{"model":"claude-sonnet-5-5","served_by":" ","applied_effort":"medium","usage":{"output_tokens":5}}`, ""},
		"unknown level":       {`{"model":"claude-sonnet-5-5","applied_effort":"custom","usage":{"output_tokens":5}}`, ""},
		"invalid type":        {`{"model":"claude-sonnet-5-5","applied_effort":4,"usage":{"output_tokens":5}}`, ""},
	} {
		t.Run(name, func(t *testing.T) {
			store := newHistoryRowPinStore()
			emitter := &captureSpanEmitter{}
			decision := hmmRouteDecision("claude-sonnet-5-5", 0.9)
			decision.Effort = "high"
			telem := newCaptureTelemetry()
			svc := newObservabilityRouteSvc(&fakeRouter{decision: decision}, store, emitter, telem)
			ctx, headers := routeDecisionRosterCtx("claude-sonnet-5-5,claude-opus-5-5,gpt-5.6-sol,gpt-5,gpt-6.2-sol")
			routed, err := svc.RouteAnthropicRequest(ctx, []byte(pinTestBody), headers)
			require.NoError(t, err)
			require.Equal(t, "high", routed.Effort)
			require.Eventually(t, func() bool { return store.historyRow().LastServedModel != "" }, 2*time.Second, 10*time.Millisecond)

			engine := gin.New()
			engine.POST("/v1/route/usage", anthropicapi.RouteUsageHandler(proxy.NewRouteUsageRecorder(svc)))
			req := httptest.NewRequestWithContext(ctx, http.MethodPost, "/v1/route/usage", strings.NewReader(tc.body))
			req.Header.Set(anthropicapi.HeaderRouteToken, routed.UsageToken)
			rec := httptest.NewRecorder()
			engine.ServeHTTP(rec, req)
			require.Equal(t, http.StatusAccepted, rec.Code)
			row := telem.firstRow(t)
			assert.Equal(t, int32(5), row.OutputTokens)
			assert.Equal(t, "high", row.EffortSelected)
			if tc.want == "" {
				assert.Equal(t, "high", row.EffortSent)
				assert.Equal(t, "arm", row.EffortSource)
			} else {
				assert.Equal(t, tc.want, row.EffortSent)
				assert.Equal(t, "gateway_report", row.EffortSource)
			}
			replayApplied, err := proxy.NewRouteUsageRecorder(svc).RecordRouteUsage(ctx, routed.UsageToken, router.RouteUsageReport{
				Model: routed.Model, AppliedEffort: "low", OutputTokens: 10,
			})
			require.NoError(t, err)
			assert.False(t, replayApplied)
			spans := emitter.spansByName("router.upstream")
			require.Len(t, spans, 1)
			assert.Equal(t, tc.want, spanStringAttr(spans[0], "routing.gateway_applied_effort"))
			assert.Empty(t, spanStringAttr(spans[0], "routing.gateway_recommended_effort"))
			assert.Empty(t, spanStringAttr(spans[0], "routing.sent_effort"))
		})
	}
}

func TestRouteObservability_CompactRouteEmitsDecisionSpanAndUsageRecordsTelemetryOnce(t *testing.T) {
	store := newHistoryRowPinStore()
	emitter := &captureSpanEmitter{}
	telem := newDedupCaptureTelemetry()
	svc := newObservabilityRouteSvc(&fakeRouter{decision: hmmRouteDecision("claude-sonnet-5-5", 0.9)}, store, emitter, telem)

	baseCtx, headers := routeDecisionCtx(flags.RouteDecisionFormatCompact)
	baseCtx = context.WithValue(baseCtx, requestcontext.ExternalIDContextKey{}, "test-org")
	routeCtx := context.WithValue(baseCtx, auth.UserIDContextKey{}, "router-user-1")

	routed, err := svc.RouteAnthropicRequest(routeCtx, []byte(pinTestBody), headers)
	require.NoError(t, err)
	require.NotEmpty(t, routed.UsageToken)
	require.Eventually(t, func() bool { return store.historyRow().LastServedModel != "" }, 2*time.Second, 10*time.Millisecond)

	decisionSpans := emitter.spansByName("router.decision")
	require.Len(t, decisionSpans, 1, "compact /v1/route must emit a router.decision span")
	decisionSpan := decisionSpans[0]
	spanRequestID := spanStringAttr(decisionSpan, "request_id")
	assert.NotEmpty(t, spanRequestID)
	assert.Equal(t, "router-user-1", spanStringAttr(decisionSpan, "router_user_id"))
	assert.Equal(t, "claude-opus-4-7", spanStringAttr(decisionSpan, "requested.model"))
	assert.Equal(t, "claude-sonnet-5-5", spanStringAttr(decisionSpan, "decision.model"))
	assert.Equal(t, providers.ProviderAnthropic, spanStringAttr(decisionSpan, "decision.provider"))
	assert.NotEmpty(t, spanStringAttr(decisionSpan, "decision.reason"))
	assert.NotEmpty(t, spanStringAttr(decisionSpan, "routing.session_key"))
	assert.Equal(t, "route-decision-session", spanStringAttr(decisionSpan, "client.session_id"))
	assert.Equal(t, "key-1", spanStringAttr(decisionSpan, "api_key_id"))

	report := router.RouteUsageReport{
		Model:                      routed.Model,
		StopReason:                 "max_tokens",
		OutputLimitReached:         true,
		InputTokens:                120,
		CacheReadInputTokens:       9000,
		CacheCreationInputTokens:   300,
		CacheCreation1hInputTokens: 200,
		OutputTokens:               450,
	}
	applied, err := proxy.NewRouteUsageRecorder(svc).RecordRouteUsage(baseCtx, routed.UsageToken, report)
	require.NoError(t, err)
	require.True(t, applied)

	require.Eventually(t, func() bool {
		telem.mu.Lock()
		defer telem.mu.Unlock()
		return len(telem.rows) == 1
	}, 2*time.Second, 10*time.Millisecond, "RecordRouteUsage must insert a model_router_request_telemetry row")

	again, err := proxy.NewRouteUsageRecorder(svc).RecordRouteUsage(baseCtx, routed.UsageToken, report)
	require.NoError(t, err)
	assert.False(t, again)

	time.Sleep(50 * time.Millisecond)
	telem.mu.Lock()
	defer telem.mu.Unlock()
	require.Len(t, telem.rows, 1, "repeated /v1/route/usage callback must not duplicate telemetry rows")

	row := telem.rows[0]
	upstreams := emitter.spansByName("router.upstream")
	require.Len(t, upstreams, 1)
	upstream := upstreams[0]
	assert.Equal(t, row.Timestamp, upstream.Start)
	assert.Equal(t, "test-org", spanStringAttr(upstream, "external_id"))
	assert.Equal(t, spanRequestID, spanStringAttr(upstream, "request_id"))
	assert.Equal(t, row.RouterUserID, spanStringAttr(upstream, "router_user_id"))
	assert.Equal(t, row.APIKeyID, spanStringAttr(upstream, "api_key_id"))
	assert.Equal(t, row.SessionID, spanStringAttr(upstream, "client.session_id"))
	assert.Equal(t, row.DecisionModel, spanStringAttr(upstream, "decision.model"))
	attrs := make(map[string]telemetry.AttrValue)
	for _, attr := range upstream.Attrs {
		attrs[attr.Key] = attr.Value
	}
	assert.Equal(t, int64(row.InputTokens), attrs["usage.input_tokens"].GetIntValue())
	assert.Equal(t, int64(row.OutputTokens), attrs["usage.output_tokens"].GetIntValue())
	assert.Equal(t, int64(9000), attrs["usage.cache_read_input_tokens"].GetIntValue())
	assert.Equal(t, int64(300), attrs["usage.cache_creation_input_tokens"].GetIntValue())
	assert.Equal(t, int64(200), attrs["usage.cache_creation_1h_input_tokens"].GetIntValue())
	assert.InDelta(t, row.ActualInputCostUSD, attrs["cost.actual_input_usd"].GetDoubleValue(), 1e-12)
	assert.InDelta(t, row.RequestedOutputCostUSD, attrs["cost.requested_output_usd"].GetDoubleValue(), 1e-12)
	assert.Equal(t, "router.upstream", row.SpanType)
	assert.Equal(t, spanRequestID, row.RequestID)
	assert.Equal(t, "key-1", row.APIKeyID)
	assert.Equal(t, "router-user-1", row.RouterUserID)
	assert.Equal(t, "claude-opus-4-7", row.RequestedModel)
	assert.Equal(t, "claude-sonnet-5-5", row.DecisionModel)
	assert.Equal(t, providers.ProviderAnthropic, row.DecisionProvider)
	assert.NotEmpty(t, row.DecisionReason)
	assert.Equal(t, int32(120), row.InputTokens)
	assert.Equal(t, int32(450), row.OutputTokens)
	require.NotNil(t, row.CacheCreationTokens)
	assert.Equal(t, int32(300), *row.CacheCreationTokens)
	require.NotNil(t, row.CacheCreation1hTokens)
	assert.Equal(t, int32(200), *row.CacheCreation1hTokens)
	require.NotNil(t, row.CacheReadTokens)
	assert.Equal(t, int32(9000), *row.CacheReadTokens)
	assert.Greater(t, row.ActualInputCostUSD, 0.0)
	assert.Greater(t, row.ActualOutputCostUSD, 0.0)
	assert.Greater(t, row.RequestedInputCostUSD, 0.0)
	assert.Greater(t, row.RequestedOutputCostUSD, 0.0)
	assert.Equal(t, int32(http.StatusOK), row.UpstreamStatusCode)
	assert.Equal(t, "route-decision-session", row.SessionID)
	assert.Equal(t, string(router.DefaultStrategy), row.Strategy)
	require.NotNil(t, row.StopReason)
	assert.Equal(t, "max_tokens", *row.StopReason)
	assert.NotEmpty(t, row.SessionKey)
}

func TestRouteObservability_FallbackServedModelReflectedInTelemetry(t *testing.T) {
	store := newHistoryRowPinStore()
	emitter := &captureSpanEmitter{}
	telem := newCaptureTelemetry()
	svc := newObservabilityRouteSvc(&fakeRouter{decision: hmmRouteDecision("claude-sonnet-5-5", 0.9)}, store, emitter, telem)

	ctx, headers := routeDecisionCtx(flags.RouteDecisionFormatCompact)
	routed, err := svc.RouteAnthropicRequest(ctx, []byte(pinTestBody), headers)
	require.NoError(t, err)
	require.Equal(t, "claude-sonnet-5-5", routed.Model)
	require.Eventually(t, func() bool { return store.historyRow().LastServedModel != "" }, 2*time.Second, 10*time.Millisecond)

	applied, err := proxy.NewRouteUsageRecorder(svc).RecordRouteUsage(ctx, routed.UsageToken, router.RouteUsageReport{
		Model:        "claude-opus-5-5",
		InputTokens:  1000,
		OutputTokens: 1000,
	})
	require.NoError(t, err)
	require.True(t, applied)

	require.Eventually(t, func() bool {
		telem.mu.Lock()
		defer telem.mu.Unlock()
		return len(telem.rows) == 1
	}, 2*time.Second, 10*time.Millisecond)

	telem.mu.Lock()
	defer telem.mu.Unlock()
	assert.Equal(t, "claude-opus-5-5", telem.rows[0].DecisionModel)
	upstreams := emitter.spansByName("router.upstream")
	require.Len(t, upstreams, 1)
	assert.Equal(t, "claude-opus-5-5", spanStringAttr(upstreams[0], "decision.model"))
	assert.Greater(t, telem.rows[0].ActualOutputCostUSD, 0.0)
}

func TestRouteObservability_LateCallbackStillRecordsTelemetry(t *testing.T) {
	store := newHistoryRowPinStore()
	emitter := &captureSpanEmitter{}
	telem := newDedupCaptureTelemetry()
	svc := newObservabilityRouteSvc(&fakeRouter{decision: hmmRouteDecision("claude-sonnet-5-5", 0.9)}, store, emitter, telem)

	ctx, headers := routeDecisionCtx(flags.RouteDecisionFormatCompact)
	turn1, err := svc.RouteAnthropicRequest(ctx, []byte(pinTestBody), headers)
	require.NoError(t, err)
	require.Eventually(t, func() bool { return store.historyRow().LastServedModel != "" }, 2*time.Second, 10*time.Millisecond)

	turn2, err := svc.RouteAnthropicRequest(ctx, []byte(pinTestBody), headers)
	require.NoError(t, err)
	require.NotEqual(t, turn1.UsageToken, turn2.UsageToken)

	applied1, err := proxy.NewRouteUsageRecorder(svc).RecordRouteUsage(ctx, turn1.UsageToken, router.RouteUsageReport{
		Model:        turn1.Model,
		InputTokens:  100,
		OutputTokens: 200,
	})
	require.NoError(t, err)
	assert.False(t, applied1, "superseded turn should not overwrite latest history row")
	require.Len(t, emitter.spansByName("router.upstream"), 1)

	require.Eventually(t, func() bool {
		telem.mu.Lock()
		defer telem.mu.Unlock()
		return len(telem.rows) == 1
	}, 2*time.Second, 10*time.Millisecond, "late callback must still record telemetry row")
}
