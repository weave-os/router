package proxy_test

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"maps"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/golang-jwt/jwt/v5"
	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"weave-os/router/internal/auth"
	"weave-os/router/internal/conversation"
	"weave-os/router/internal/flags"
	"weave-os/router/internal/providers"
	"weave-os/router/internal/proxy"
	"weave-os/router/internal/requestcontext"
	"weave-os/router/internal/router"
	"weave-os/router/internal/router/sessionpin"
	"weave-os/router/internal/routingpolicy"
)

func routeTokenClaims(t *testing.T, token string) map[string]any {
	t.Helper()
	parts := strings.Split(token, ".")
	require.Len(t, parts, 3)
	raw, err := base64.RawURLEncoding.DecodeString(parts[1])
	require.NoError(t, err)
	claims := map[string]any{}
	require.NoError(t, json.Unmarshal(raw, &claims))
	return claims
}

func TestRouteUsageToken_CarriesOnlyIssuerExpiryAndRouteID(t *testing.T) {
	store := newHistoryRowPinStore()
	svc := newHMMRouteDecisionSvc(&fakeRouter{decision: hmmRouteDecision("claude-sonnet-5-5", 0.9)}, store).WithPiHandoffSecret(routeUsageTestSecret)
	ctx, headers := routeDecisionCtx(flags.RouteDecisionFormatCompact)

	routed, err := svc.RouteAnthropicRequest(context.WithValue(ctx, auth.UserIDContextKey{}, "router-user-1"), []byte(pinTestBody), headers)
	require.NoError(t, err)
	require.NotEmpty(t, routed.UsageToken)

	claims := routeTokenClaims(t, routed.UsageToken)
	assert.ElementsMatch(t, []string{"iss", "exp", "jti"}, slices.Collect(maps.Keys(claims)), "the route token is a bare signed reference")
	assert.Equal(t, "weave-route-usage-v2", claims["iss"])
	routeID, ok := claims["jti"].(string)
	require.True(t, ok)
	assert.NotEqual(t, uuid.Nil, uuid.MustParse(routeID), "the route ID is a random UUID")
}

func TestRecordRouteUsage_AnotherInstallationCannotConsumeTheDecision(t *testing.T) {
	store := newHistoryRowPinStore()
	svc := newHMMRouteDecisionSvc(&fakeRouter{decision: hmmRouteDecision("claude-sonnet-5-5", 0.9)}, store).WithPiHandoffSecret(routeUsageTestSecret)
	ctx, headers := routeDecisionCtx(flags.RouteDecisionFormatCompact)
	routed, err := svc.RouteAnthropicRequest(ctx, []byte(pinTestBody), headers)
	require.NoError(t, err)
	require.Eventually(t, func() bool { return store.historyRow().LastServedModel != "" }, 2*time.Second, 10*time.Millisecond)
	report := router.RouteUsageReport{Model: routed.Model, InputTokens: 10, OutputTokens: 20}

	_, err = proxy.NewRouteUsageRecorder(svc).RecordRouteUsage(authedCtx(uuid.New().String()), routed.UsageToken, report)
	require.ErrorIs(t, err, router.ErrRouteUsageTokenInvalid)

	applied, err := proxy.NewRouteUsageRecorder(svc).RecordRouteUsage(ctx, routed.UsageToken, report)
	require.NoError(t, err)
	assert.True(t, applied, "the owning installation's callback still applies")
}

func TestRecordRouteUsage_TelemetryKeepsTheDecisionTimeKeyAndUser(t *testing.T) {
	store := newHistoryRowPinStore()
	telem := newDedupCaptureTelemetry()
	svc := newObservabilityRouteSvc(&fakeRouter{decision: hmmRouteDecision("claude-sonnet-5-5", 0.9)}, store, &captureSpanEmitter{}, telem)
	ctx, headers := routeDecisionCtx(flags.RouteDecisionFormatCompact)
	routed, err := svc.RouteAnthropicRequest(context.WithValue(ctx, auth.UserIDContextKey{}, "router-user-1"), []byte(pinTestBody), headers)
	require.NoError(t, err)
	require.Eventually(t, func() bool { return store.historyRow().LastServedModel != "" }, 2*time.Second, 10*time.Millisecond)

	gatewayCtx := context.WithValue(context.WithValue(ctx, requestcontext.APIKeyIDContextKey{}, "gateway-key"), auth.UserIDContextKey{}, "gateway-user")
	applied, err := proxy.NewRouteUsageRecorder(svc).RecordRouteUsage(gatewayCtx, routed.UsageToken, router.RouteUsageReport{Model: routed.Model, InputTokens: 10, OutputTokens: 20})
	require.NoError(t, err)
	require.True(t, applied)

	require.Eventually(t, func() bool { telem.mu.Lock(); defer telem.mu.Unlock(); return len(telem.rows) == 1 }, 2*time.Second, 10*time.Millisecond)
	telem.mu.Lock()
	defer telem.mu.Unlock()
	assert.Equal(t, "key-1", telem.rows[0].APIKeyID)
	assert.Equal(t, "router-user-1", telem.rows[0].RouterUserID)
}

func TestRecordRouteUsage_ForcedTurnCallbackWritesTheForcedTelemetryRow(t *testing.T) {
	store := &forceControlPinStore{fakePinStore: newFakePinStore(), control: map[string]sessionpin.Pin{}}
	telem := newDedupCaptureTelemetry()
	svc := newObservabilityRouteSvc(&fakeRouter{decision: router.Decision{Provider: providers.ProviderAnthropic, Model: "claude-sonnet-5-5", Reason: "cluster:v0.2"}}, store, &captureSpanEmitter{}, telem)
	ctx := flags.WithOverrides(authedCtx(uuid.New().String()), flags.Overrides{Strings: map[flags.Key]string{flags.KeyRouteDecisionFormat: string(flags.RouteDecisionFormatCompact)}})
	forced := routeForceHeaders()
	forced.Set(requestcontext.ForceModelHeader, "claude-opus-5-5")

	routed, err := svc.RouteAnthropicRequest(ctx, []byte(routeForceFollowUp), forced)
	require.NoError(t, err)
	require.NotEmpty(t, routed.UsageToken)
	applied, err := proxy.NewRouteUsageRecorder(svc).RecordRouteUsage(ctx, routed.UsageToken, router.RouteUsageReport{Model: routed.Model, InputTokens: 10, OutputTokens: 20})
	require.NoError(t, err)
	require.True(t, applied)

	require.Eventually(t, func() bool { telem.mu.Lock(); defer telem.mu.Unlock(); return len(telem.rows) == 1 }, 2*time.Second, 10*time.Millisecond)
	telem.mu.Lock()
	defer telem.mu.Unlock()
	assert.Equal(t, "claude-opus-5-5", telem.rows[0].DecisionModel)
	assert.True(t, routingpolicy.IsUserForcedReason(telem.rows[0].DecisionReason), telem.rows[0].DecisionReason)
	assert.Equal(t, int32(20), telem.rows[0].OutputTokens)
}

func TestRouteAnthropicRequest_ReturnsTheDecisionWithoutATokenWhenTheDecisionWriteFails(t *testing.T) {
	store := newHistoryRowPinStore()
	store.routeDecisions.writeErr = errors.New("database unavailable")
	svc := newHMMRouteDecisionSvc(&fakeRouter{decision: hmmRouteDecision("claude-sonnet-5-5", 0.9)}, store).WithPiHandoffSecret(routeUsageTestSecret)
	ctx, headers := routeDecisionCtx(flags.RouteDecisionFormatCompact)

	routed, err := svc.RouteAnthropicRequest(ctx, []byte(pinTestBody), headers)

	require.NoError(t, err)
	assert.Equal(t, "claude-sonnet-5-5", routed.Model)
	assert.Empty(t, routed.UsageToken)
}

func TestRecordRouteUsage_AcceptsALegacyTokenMintedBeforeDecisionsMovedServerSide(t *testing.T) {
	store := newHistoryRowPinStore()
	svc := newHMMRouteDecisionSvc(&fakeRouter{decision: hmmRouteDecision("claude-sonnet-5-5", 0.9)}, store).WithPiHandoffSecret(routeUsageTestSecret)
	ctx, headers := routeDecisionCtx(flags.RouteDecisionFormatCompact)
	_, err := svc.RouteAnthropicRequest(ctx, []byte(pinTestBody), headers)
	require.NoError(t, err)
	require.Eventually(t, func() bool { return store.historyRow().LastServedModel != "" }, 2*time.Second, 10*time.Millisecond)
	row := store.historyRow()
	legacy, err := jwt.NewWithClaims(jwt.SigningMethodHS256, conversation.LegacyRouteUsageClaims{
		RegisteredClaims: jwt.RegisteredClaims{Issuer: conversation.LegacyRouteUsageTokenIssuer, ExpiresAt: jwt.NewNumericDate(time.Now().Add(time.Hour))},
		InstallationID:   uuid.MustParse(requestcontext.InstallationIDFromContext(ctx).String()),
		SessionKey:       row.SessionKey, PinRole: strings.TrimSuffix(row.Role, "_hmm_history"), Strategy: row.Strategy,
		ServedModel: row.LastServedModel, ServedProvider: providers.ProviderAnthropic, DecidedAtMicros: row.LastTurnEndedAt.UnixMicro(),
	}).SignedString([]byte(routeUsageTestSecret))
	require.NoError(t, err)

	applied, err := proxy.NewRouteUsageRecorder(svc).RecordRouteUsage(ctx, legacy, router.RouteUsageReport{Model: row.LastServedModel, InputTokens: 33, OutputTokens: 44})

	require.NoError(t, err)
	assert.True(t, applied)
	assert.Equal(t, 44, store.historyRow().LastOutputTokens)
}
