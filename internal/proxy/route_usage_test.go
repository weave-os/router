package proxy_test

import (
	"net/http"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"weave-os/router/internal/flags"
	"weave-os/router/internal/proxy"
	"weave-os/router/internal/requestcontext"
	"weave-os/router/internal/router"
)

const routeUsageTestSecret = "route-usage-test-secret-0123456789abcdef"

func TestRecordRouteUsage_WritesGatewayUsageOntoTheDecidedHistoryRow(t *testing.T) {
	store := newHistoryRowPinStore()
	svc := newHMMRouteDecisionSvc(&fakeRouter{decision: hmmRouteDecision("claude-sonnet-5-5", 0.9)}, store).WithPiHandoffSecret(routeUsageTestSecret)
	ctx, headers := routeDecisionCtx(flags.RouteDecisionFormatCompact)

	routed, err := svc.RouteAnthropicRequest(ctx, []byte(pinTestBody), headers)
	require.NoError(t, err)
	require.NotEmpty(t, routed.UsageToken)
	require.Eventually(t, func() bool { return store.historyRow().LastServedModel != "" }, 2*time.Second, 10*time.Millisecond)

	report := router.RouteUsageReport{Model: routed.Model, OutputLimitReached: true, InputTokens: 120, CacheReadInputTokens: 9000, CacheCreationInputTokens: 300, OutputTokens: 450}
	applied, err := proxy.NewRouteUsageRecorder(svc).RecordRouteUsage(ctx, routed.UsageToken, report)

	require.NoError(t, err)
	assert.True(t, applied)
	row := store.historyRow()
	assert.Equal(t, []int{120, 9000, 300, 450}, []int{row.LastInputTokens, row.LastCachedReadTokens, row.LastCachedWriteTokens, row.LastOutputTokens})
	assert.Equal(t, "claude-sonnet-5-5", row.LastServedModel)

	again, err := proxy.NewRouteUsageRecorder(svc).RecordRouteUsage(ctx, routed.UsageToken, report)
	require.NoError(t, err)
	assert.False(t, again, "a repeated callback must not apply twice")
}

func TestRecordRouteUsage_IgnoresACallbackForAnOlderDecision(t *testing.T) {
	store := newHistoryRowPinStore()
	svc := newHMMRouteDecisionSvc(&fakeRouter{decision: hmmRouteDecision("claude-sonnet-5-5", 0.9)}, store).WithPiHandoffSecret(routeUsageTestSecret)
	ctx, headers := routeDecisionCtx(flags.RouteDecisionFormatCompact)

	first, err := svc.RouteAnthropicRequest(ctx, []byte(pinTestBody), headers)
	require.NoError(t, err)
	require.Eventually(t, func() bool { return store.historyRow().LastServedModel != "" }, 2*time.Second, 10*time.Millisecond)
	firstEnded := store.historyRow().LastTurnEndedAt
	_, err = svc.RouteAnthropicRequest(ctx, []byte(pinTestBody), headers)
	require.NoError(t, err)
	require.Eventually(t, func() bool { return !store.historyRow().LastTurnEndedAt.Equal(firstEnded) }, 2*time.Second, time.Millisecond)

	applied, err := proxy.NewRouteUsageRecorder(svc).RecordRouteUsage(ctx, first.UsageToken, router.RouteUsageReport{Model: first.Model, InputTokens: 10})

	require.NoError(t, err)
	assert.False(t, applied)
	assert.Zero(t, store.historyRow().LastInputTokens)
}

func TestRecordRouteUsage_RejectsATokenItDidNotIssue(t *testing.T) {
	svc := newHMMRouteDecisionSvc(&fakeRouter{decision: hmmRouteDecision("claude-sonnet-5-5", 0.9)}, newHistoryRowPinStore()).WithPiHandoffSecret(routeUsageTestSecret)
	ctx, _ := routeDecisionCtx(flags.RouteDecisionFormatCompact)

	_, err := proxy.NewRouteUsageRecorder(svc).RecordRouteUsage(ctx, "not-a-token", router.RouteUsageReport{Model: "claude-sonnet-5-5"})

	assert.ErrorIs(t, err, router.ErrRouteUsageTokenInvalid)
}

func TestRouteAnthropicRequest_IssuesNoUsageTokenWithoutASigningSecret(t *testing.T) {
	svc := newHMMRouteDecisionSvc(&fakeRouter{decision: hmmRouteDecision("claude-sonnet-5-5", 0.9)}, newHistoryRowPinStore())
	ctx, headers := routeDecisionCtx(flags.RouteDecisionFormatCompact)

	routed, err := svc.RouteAnthropicRequest(ctx, []byte(pinTestBody), headers)

	require.NoError(t, err)
	assert.Empty(t, routed.UsageToken)
}

func TestRecordRouteUsage_TreatsAnUnrecognizedServedNameAsTheDecidedModel(t *testing.T) {
	store := newHistoryRowPinStore()
	svc := newHMMRouteDecisionSvc(&fakeRouter{decision: hmmRouteDecision("claude-sonnet-5-5", 0.9)}, store).WithPiHandoffSecret(routeUsageTestSecret)
	ctx, headers := routeDecisionCtx(flags.RouteDecisionFormatCompact)
	routed, err := svc.RouteAnthropicRequest(ctx, []byte(pinTestBody), headers)
	require.NoError(t, err)
	require.Eventually(t, func() bool { return store.historyRow().LastServedModel != "" }, 2*time.Second, 10*time.Millisecond)

	applied, err := proxy.NewRouteUsageRecorder(svc).RecordRouteUsage(ctx, routed.UsageToken, router.RouteUsageReport{Model: "gateway-native-sonnet-name", InputTokens: 7})

	require.NoError(t, err)
	assert.True(t, applied)
	assert.Equal(t, "claude-sonnet-5-5", store.historyRow().LastServedModel)
	assert.Equal(t, 7, store.historyRow().LastInputTokens)
}

func TestRecordRouteUsage_GatewayCallbackWithoutASessionHeaderUsesTheTokensSession(t *testing.T) {
	store := newHistoryRowPinStore()
	svc := newHMMRouteDecisionSvc(&fakeRouter{decision: hmmRouteDecision("claude-sonnet-5-5", 0.9)}, store).WithPiHandoffSecret(routeUsageTestSecret)
	ctx, headers := routeDecisionCtx(flags.RouteDecisionFormatCompact)
	routeCtx := requestcontext.WithUpstreamGateway(ctx, requestcontext.UpstreamGatewaySession{Asserted: "gateway-session-1"}, nil)
	routed, err := svc.RouteAnthropicRequest(routeCtx, []byte(pinTestBody), headers)
	require.NoError(t, err)
	require.NotEmpty(t, routed.UsageToken)
	require.Eventually(t, func() bool { return store.historyRow().LastServedModel != "" }, 2*time.Second, 10*time.Millisecond)

	callbackCtx := requestcontext.WithUpstreamGateway(ctx, requestcontext.UpstreamGatewaySession{}, http.Header{})
	applied, err := proxy.NewRouteUsageRecorder(svc).RecordRouteUsage(callbackCtx, routed.UsageToken, router.RouteUsageReport{Model: routed.Model, InputTokens: 5})

	require.NoError(t, err)
	assert.True(t, applied)
	assert.Equal(t, 5, store.historyRow().LastInputTokens)
}

func TestRouteAnthropicRequest_IssuesNoUsageTokenForAGatewayTurnWithoutASession(t *testing.T) {
	svc := newHMMRouteDecisionSvc(&fakeRouter{decision: hmmRouteDecision("claude-sonnet-5-5", 0.9)}, newHistoryRowPinStore()).WithPiHandoffSecret(routeUsageTestSecret)
	ctx, headers := routeDecisionCtx(flags.RouteDecisionFormatCompact)
	ctx = requestcontext.WithUpstreamGateway(ctx, requestcontext.UpstreamGatewaySession{}, http.Header{})

	routed, err := svc.RouteAnthropicRequest(ctx, []byte(pinTestBody), headers)

	require.NoError(t, err)
	assert.Empty(t, routed.UsageToken)
}
