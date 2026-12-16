package proxy

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"sync"
	"testing"
	"time"

	"weave-os/router/internal/auth"
	"weave-os/router/internal/credentials"
	"weave-os/router/internal/providers"
	"weave-os/router/internal/requestcontext"
	"weave-os/router/internal/router"
	"weave-os/router/internal/router/catalog"
	"weave-os/router/internal/router/taskarm"
	"weave-os/router/internal/router/turntype"
	"weave-os/router/internal/routingpolicy"
	"weave-os/router/internal/subscriptions/entitlement"
	"weave-os/router/internal/telemetry"
	"weave-os/router/internal/usage"

	"github.com/google/uuid"
	"github.com/stretchr/testify/require"
	"github.com/tidwall/gjson"
)

func serviceTurn() (context.Context, settlementBillingFacts) {
	ctx := auxTestContext(uuid.New())
	ctx = context.WithValue(ctx, auth.UserIDContextKey{}, "member")
	ctx = context.WithValue(ctx, requestcontext.APIKeyIDContextKey{}, "team-key")
	ctx = requestcontext.WithCredentials(ctx, &requestcontext.Credentials{Source: requestcontext.SourceBYOK, APIKey: []byte("synthetic")})
	start := time.Date(2026, 6, 1, 0, 0, 1, 0, time.UTC)
	extractor := telemetry.NewUsageExtractor("openai")
	extractor.RecordProviderUsage(usage.ParseOpenAI(gjson.Parse(`{"input_tokens":1000,"output_tokens":30,"input_tokens_details":{"cached_tokens":900,"cache_write_tokens":40},"output_tokens_details":{"reasoning_tokens":10}}`)))
	return ctx, settlementBillingFacts{
		requestID: auxTestRequestID, externalID: auxTestOrgID, requestStart: start,
		requestedModel: auxTestModel, decision: router.Decision{Provider: "openai", Model: auxTestModel, Reason: "sticky"},
		finalProvider: "openai", extractor: extractor,
		routeRes:   routingpolicy.TurnRoute{TurnType: turntype.ToolResult, StickyHit: true},
		usage:      settlementTurnUsage{in: 1000, out: 30, cacheCreation: 40, cacheRead: 900},
		actPricing: catalog.Pricing{InputUSDPer1M: 10},
	}
}

func TestRouterServiceSettlement(t *testing.T) {
	ctx, turn := serviceTurn()
	admitted := turn.requestStart.Add(-2 * time.Second)
	ctx = entitlement.WithAdmission(ctx, "member-subject", entitlement.Admission{AdmittedAt: admitted, Outcome: entitlement.AdmissionNotSubscribed})
	s, repo, _ := auxTestService(t)
	s.billing.WithByokFeeRate(0)
	settlementBilling(ctx, s, turn)
	require.Nil(t, repo.snapshot()[0].Settlement)
	s.billing.WithRouterServiceCapture(true)
	settlementBilling(ctx, s, turn)
	debit := repo.snapshot()[1]
	require.Equal(t, turn.requestID, debit.IdempotencyKey)
	require.Zero(t, debit.DeltaUsdMicros)
	require.Zero(t, debit.FeeUsdMicros)
	require.NotNil(t, debit.Settlement)
	require.Equal(t, admitted, debit.Settlement.AdmittedAt)
	facts := debit.Settlement.Facts
	require.Equal(t, "member", facts.RouterUserID)
	require.Equal(t, "team-key", facts.APIKeyID)
	require.Equal(t, "member-subject", facts.SubscriberID)
	require.Equal(t, "customer_key", facts.FundingSource)
	require.Empty(t, facts.ExclusionReason)
	require.True(t, facts.Automatic)
	require.Equal(t, "fresh_input_v1", facts.TokenFormat)
	require.Equal(t, 60, facts.InputTokens)
	require.Equal(t, 900, facts.CacheReadTokens)
	require.Equal(t, 40, facts.CacheCreationTokens)
	require.Equal(t, 30, facts.OutputTokens)

	s.billing.WithByokFeeRate(0.05)
	settlementBilling(ctx, s, turn)
	legacy := repo.snapshot()[2]
	require.Negative(t, legacy.FeeUsdMicros)
	require.True(t, legacy.Settlement.Facts.LegacyFeeEnabled)
	require.Equal(t, "legacy_fee", legacy.Settlement.Facts.ExclusionReason)
	turn.actPricing = catalog.Pricing{}
	settlementBilling(ctx, s, turn)
	require.Equal(t, "legacy_fee", repo.snapshot()[3].Settlement.Facts.ExclusionReason)
}

func TestRouterServiceEntitlement(t *testing.T) {
	ctx, turn := serviceTurn()
	s, repo, _ := auxTestService(t)
	s.billing.WithRouterServiceCapture(true).WithByokFeeRate(0)
	settlementBilling(ctx, s, turn)
	require.Equal(t, "identity_unverified", repo.snapshot()[0].Settlement.Facts.ExclusionReason)
	for _, plan := range []entitlement.Plan{entitlement.PlanMax, entitlement.PlanBoost} {
		for _, status := range []entitlement.AdmissionOutcome{entitlement.AdmissionCovered, entitlement.AdmissionExhausted} {
			scoped := entitlement.WithAdmission(ctx, "subscriber", entitlement.Admission{Outcome: status, Plan: plan, EntitlementVersion: 7, AdmittedAt: turn.requestStart})
			settlementBilling(scoped, s, turn)
			rows := repo.snapshot()
			facts := rows[len(rows)-1].Settlement.Facts
			require.Equal(t, plan, facts.EntitlementPlan)
			require.Equal(t, int64(7), facts.EntitlementVersion)
			require.Equal(t, status, facts.EntitlementStatus)
			require.Equal(t, "seat", facts.ExclusionReason)
		}
	}
}

func TestRouterServiceExcludesNonAutomaticTurns(t *testing.T) {
	ctx, turn := serviceTurn()
	s, _, _ := auxTestService(t)
	s.billing.WithRouterServiceCapture(true)
	for _, route := range []routingpolicy.TurnRoute{
		{TurnType: turntype.MainLoop, UserForced: true},
		{TurnType: turntype.MainLoop, HardPinned: true},
		{TurnType: turntype.ToolResult, CallerModelPassthrough: true},
		{TurnType: turntype.Classifier}, {TurnType: turntype.Probe}, {TurnType: turntype.TitleGen},
	} {
		turn.routeRes = route
		require.False(t, serviceSelection(ctx, s, turn).Automatic)
	}
	turn.routeRes = routingpolicy.TurnRoute{TurnType: turntype.MainLoop}
	turn.forcedCluster = true
	require.False(t, serviceSelection(ctx, s, turn).Automatic)
	turn.forcedCluster = false
	turn.decision.Metadata = &router.RoutingMetadata{SelectionTrace: &router.SelectionTrace{OverrideReason: router.SelectionOverrideForceCluster}}
	require.False(t, serviceSelection(ctx, s, turn).Automatic)
	turn.decision.Metadata = nil
	turn.taskArm = taskArmTurn{assigned: true, assignment: taskarm.Assignment{Arm: taskarm.ArmControl}}
	require.False(t, serviceSelection(ctx, s, turn).Automatic)
}

func TestRouterServiceDelivery(t *testing.T) {
	ctx, turn := serviceTurn()
	s, repo, _ := auxTestService(t)
	s.billing.WithRouterServiceCapture(true).WithByokFeeRate(0)
	turn.shadowMode = true
	settlementBilling(ctx, s, turn)
	turn.shadowMode = false
	turn.proxyErr = errors.New("failed attempt")
	settlementBilling(ctx, s, turn)
	require.Empty(t, repo.snapshot())
	canceled, cancel := context.WithCancel(ctx)
	cancel()
	turn.proxyErr = context.Canceled
	settlementBilling(canceled, s, turn)
	require.Len(t, repo.snapshot(), 1)
	require.Equal(t, "delivery_unconfirmed", repo.snapshot()[0].Settlement.Facts.ExclusionReason)
}

func TestRouterServiceWinningFunding(t *testing.T) {
	ctx, turn := serviceTurn()
	s, _, _ := auxTestService(t)
	s.billing.WithRouterServiceCapture(true)
	winner := &credentials.ManagedSubscriptionUsage{Finished: true}
	ctx = context.WithValue(ctx, credentials.ManagedSubscriptionUsageContextKey{}, winner)
	require.Equal(t, "weave", serviceSelection(ctx, s, turn).FundingSource)
	winner.WinningCredentials = &requestcontext.Credentials{Source: requestcontext.SourceClient, APIKey: []byte("synthetic")}
	require.Equal(t, "customer_key", serviceSelection(ctx, s, turn).FundingSource)
	winner.WinningCredentials = &requestcontext.Credentials{OAuth: true, Source: requestcontext.SourceSubscription, APIKey: []byte("synthetic")}
	require.Equal(t, "subscription", serviceSelection(ctx, s, turn).FundingSource)
	require.Equal(t, "unknown", credentials.WinningFunding(ctx, requestcontext.SourceSubscriptionOverage))
	ctx = credentials.WithUnifiedLimitCapture(ctx)
	headers := http.Header{}
	headers.Set("anthropic-ratelimit-unified-representative-claim", "overage")
	headers.Set("anthropic-ratelimit-unified-overage-in-use", "true")
	credentials.CaptureUnifiedLimitHeaders(ctx, headers)
	require.Equal(t, "subscription_overage", serviceSelection(ctx, s, turn).FundingSource)
	winner.WinningCredentials.SubscriptionPlan = providers.SubscriptionPlanEnterprise
	require.Equal(t, "enterprise", serviceSelection(ctx, s, turn).FundingSource)
}

func TestRouterServiceBufferedDelivery(t *testing.T) {
	ctx, turn := serviceTurn()
	s, repo, _ := auxTestService(t)
	s.billing.WithRouterServiceCapture(true).WithByokFeeRate(0)
	failed := newResponseCostBuffer(&commandWriteFailure{httptest.NewRecorder()})
	_, err := failed.Write([]byte("response"))
	require.NoError(t, err)
	turn.responseWriter = failed
	settlementBilling(ctx, s, turn)
	require.Equal(t, "delivery_unconfirmed", repo.snapshot()[0].Settlement.Facts.ExclusionReason)
	require.Error(t, failed.FlushToClient())
	client := httptest.NewRecorder()
	success := newResponseCostBuffer(client)
	_, err = success.Write([]byte("response"))
	require.NoError(t, err)
	turn.responseWriter = success
	settlementBilling(ctx, s, turn)
	require.True(t, repo.snapshot()[1].Settlement.Facts.Delivered)
	require.NoError(t, success.FlushToClient())
	require.Equal(t, "response", client.Body.String())
	ctx, deferred := withDeferredCallLog(ctx)
	calls := 0
	deferred.finalizeResponse = sync.OnceValue(func() error {
		calls++
		return errors.New("client write failed")
	})
	turn.responseWriter = client
	settlementBilling(ctx, s, turn)
	require.Equal(t, "delivery_unconfirmed", repo.snapshot()[2].Settlement.Facts.ExclusionReason)
	require.Error(t, deferred.finalizeResponse())
	require.Equal(t, 1, calls)
}
