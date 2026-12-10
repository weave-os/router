package proxy_test

import (
	"context"
	"net/http"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"weave-os/router/internal/flags"
	"weave-os/router/internal/providers"
	"weave-os/router/internal/proxy"
	"weave-os/router/internal/requestcontext"
	"weave-os/router/internal/router"
	"weave-os/router/internal/router/sessionpin"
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

func forcedRouteDecisionPair(t *testing.T) (svc *proxy.Service, store *forceControlPinStore, ctx context.Context, first, second router.RouteResult) {
	t.Helper()
	store = &forceControlPinStore{fakePinStore: newFakePinStore(), control: map[string]sessionpin.Pin{}}
	svc = newHMMRouteDecisionSvc(&fakeRouter{decision: hmmRouteDecision("claude-sonnet-5-5", 0.9)}, store).WithPiHandoffSecret(routeUsageTestSecret)
	ctx = flags.WithOverrides(authedCtx(uuid.New().String()), flags.Overrides{Strings: map[flags.Key]string{
		flags.KeyRouteDecisionFormat: string(flags.RouteDecisionFormatCompact),
	}})
	headers := routeForceHeaders()
	headers.Set(requestcontext.ForceModelHeader, "claude-opus-5-5")
	first, err := svc.RouteAnthropicRequest(ctx, []byte(routeForceFollowUp), headers)
	require.NoError(t, err)
	require.NotEmpty(t, first.UsageToken)
	second, err = svc.RouteAnthropicRequest(ctx, []byte(routeForceFollowUp), routeForceHeaders())
	require.NoError(t, err)
	require.NotEmpty(t, second.UsageToken)
	require.NotEqual(t, first.UsageToken, second.UsageToken)
	return svc, store, ctx, first, second
}

func TestRecordRouteUsage_IgnoresALateForcedReportForAnOlderDecision(t *testing.T) {
	svc, store, ctx, first, second := forcedRouteDecisionPair(t)
	record := proxy.NewRouteUsageRecorder(svc)

	applied, err := record.RecordRouteUsage(ctx, second.UsageToken, router.RouteUsageReport{Model: second.Model, InputTokens: 24, OutputTokens: 9})
	require.NoError(t, err)
	require.True(t, applied)

	applied, err = record.RecordRouteUsage(ctx, first.UsageToken, router.RouteUsageReport{Model: first.Model, InputTokens: 11})
	require.NoError(t, err)
	assert.False(t, applied, "a callback for a superseded forced decision must not apply")
	row, found := store.forceHistoryRow()
	require.True(t, found)
	assert.Equal(t, 24, row.LastInputTokens)
	assert.Equal(t, 9, row.LastOutputTokens)
}

func TestRecordRouteUsage_AppliesForcedCallbacksInDecisionOrder(t *testing.T) {
	svc, store, ctx, first, second := forcedRouteDecisionPair(t)
	record := proxy.NewRouteUsageRecorder(svc)

	applied, err := record.RecordRouteUsage(ctx, first.UsageToken, router.RouteUsageReport{Model: first.Model, InputTokens: 11})
	require.NoError(t, err)
	require.True(t, applied)
	applied, err = record.RecordRouteUsage(ctx, second.UsageToken, router.RouteUsageReport{Model: second.Model, InputTokens: 24, OutputTokens: 9})
	require.NoError(t, err)
	assert.True(t, applied)
	row, found := store.forceHistoryRow()
	require.True(t, found)
	assert.Equal(t, 24, row.LastInputTokens)
	assert.Equal(t, 9, row.LastOutputTokens)
}

func TestRecordRouteUsage_ForcedTurnCallbackUpdatesTheForceHistoryRow(t *testing.T) {
	store := &forceControlPinStore{fakePinStore: newFakePinStore(), control: map[string]sessionpin.Pin{}}
	svc := newHMMRouteDecisionSvc(&fakeRouter{decision: router.Decision{Provider: providers.ProviderAnthropic, Model: "claude-sonnet-5-5", Reason: "cluster:v0.2"}}, store).WithPiHandoffSecret(routeUsageTestSecret)
	ctx := flags.WithOverrides(authedCtx(uuid.New().String()), flags.Overrides{Strings: map[flags.Key]string{flags.KeyRouteDecisionFormat: string(flags.RouteDecisionFormatCompact)}})
	forced := routeForceHeaders()
	forced.Set(requestcontext.ForceModelHeader, "claude-opus-5-5")

	headerTurn, err := svc.RouteAnthropicRequest(ctx, []byte(routeForceFollowUp), forced)
	require.NoError(t, err)
	require.Equal(t, "claude-opus-5-5", headerTurn.Model)
	require.NotEmpty(t, headerTurn.UsageToken, "a forced turn issues a route token")
	applied, err := proxy.NewRouteUsageRecorder(svc).RecordRouteUsage(ctx, headerTurn.UsageToken, router.RouteUsageReport{Model: headerTurn.Model, InputTokens: 120, CacheReadInputTokens: 9000, CacheCreationInputTokens: 300, OutputTokens: 450})
	require.NoError(t, err)
	assert.True(t, applied)
	row, ok := store.forceHistoryRow()
	require.True(t, ok)
	assert.Equal(t, []int{120, 9000, 300, 450}, []int{row.LastInputTokens, row.LastCachedReadTokens, row.LastCachedWriteTokens, row.LastOutputTokens})
	assert.Equal(t, "claude-opus-5-5", row.LastServedModel)

	pinnedTurn, err := svc.RouteAnthropicRequest(ctx, []byte(routeForceFollowUp), routeForceHeaders())
	require.NoError(t, err)
	require.Equal(t, "claude-opus-5-5", pinnedTurn.Model)
	require.NotEmpty(t, pinnedTurn.UsageToken, "a turn served by the stored force pin issues a route token")
	report := router.RouteUsageReport{Model: pinnedTurn.Model, InputTokens: 15, OutputTokens: 0}
	applied, err = proxy.NewRouteUsageRecorder(svc).RecordRouteUsage(ctx, pinnedTurn.UsageToken, report)
	require.NoError(t, err)
	assert.True(t, applied)
	row, _ = store.forceHistoryRow()
	assert.Equal(t, []int{15, 0}, []int{row.LastInputTokens, row.LastOutputTokens})

	again, err := proxy.NewRouteUsageRecorder(svc).RecordRouteUsage(ctx, pinnedTurn.UsageToken, report)
	require.NoError(t, err)
	assert.False(t, again, "a repeated callback must not apply twice")
}
