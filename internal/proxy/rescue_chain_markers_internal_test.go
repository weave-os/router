package proxy

import (
	"context"
	"net/http"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"

	"weave-os/router/internal/providers"
	"weave-os/router/internal/requestcontext"
	"weave-os/router/internal/router"
	"weave-os/router/internal/router/hmm"
	"weave-os/router/internal/routingpolicy"
	"weave-os/router/internal/subscriptions"
)

func leftPlans(pools ...subscriptions.Provider) func(context.Context, subscriptions.Provider) bool {
	return func(_ context.Context, pool subscriptions.Provider) bool {
		for _, left := range pools {
			if left == pool {
				return true
			}
		}
		return false
	}
}

// A session that already moved off a spent plan is not told again, turn after
// turn, that it switched to a covered model; the notice only names the model.
func TestSubscriptionTargetMarker_SpentPlanNoticeIsNotRepeated(t *testing.T) {
	picked := router.Decision{Model: "claude-haiku-5-5", Provider: providers.ProviderAnthropic}
	target := router.Decision{Model: "gpt-6-luna", Provider: providers.ProviderOpenAI}
	markerFor := func(prior string, left func(context.Context, subscriptions.Provider) bool) string {
		res := routingpolicy.TurnRoute{Decision: picked, PriorServedModel: prior}
		markers := rescueMarkers{strategyPorts: hmm.ServingPorts(), header: http.Header{}, routeRes: res, sessionLeftPlan: left}
		return markers.SubscriptionTarget(context.Background(), picked, target, routingMarkerFor(res))
	}

	assert.Equal(t, "✦ **Weave Router** → gpt-6-luna · "+markerReasonBestPick+"\n\n", markerFor("gpt-6.1-terra", leftPlans(subscriptions.ProviderClaude)),
		"the session already serves on the covered plan, so the switch is an ordinary model change")
	assert.Contains(t, markerFor("claude-sonnet-5-5", leftPlans(subscriptions.ProviderClaude)), markerReasonSubscriptionCovered,
		"the turn that leaves the spent plan still says why")
	assert.Contains(t, markerFor("", leftPlans(subscriptions.ProviderClaude)), markerReasonSubscriptionCovered,
		"a first turn still says why")
	assert.Contains(t, markerFor("gpt-6.1-terra", leftPlans()), markerReasonSubscriptionCovered,
		"a plan the session has not left keeps the notice")
}

func TestSessionLeftPlanReadsThisSessionsLedger(t *testing.T) {
	now := time.Date(2026, 1, 2, 3, 0, 0, 0, time.UTC)
	svc := &Service{clock: func() time.Time { return now }}
	session := requestcontext.WithClientIdentity(context.Background(), requestcontext.ClientIdentity{SessionID: "session-a"})
	sessionLeftPlan := sessionLeftPlanOf(svc)

	assert.False(t, sessionLeftPlan(session, subscriptions.ProviderClaude), "nothing recorded yet")
	svc.credentials.SessionSpentPlans.Mark(sessionHoldOwner(session), subscriptions.ProviderClaude, now.Add(time.Hour), time.Time{})
	assert.True(t, sessionLeftPlan(session, subscriptions.ProviderClaude))
	assert.False(t, sessionLeftPlan(session, subscriptions.ProviderCodex), "only the spent pool is left")
	assert.False(t, sessionLeftPlan(context.Background(), subscriptions.ProviderClaude), "a request without a session has no ledger")
	other := requestcontext.WithClientIdentity(context.Background(), requestcontext.ClientIdentity{SessionID: "session-b"})
	assert.False(t, sessionLeftPlan(other, subscriptions.ProviderClaude), "another session's ledger is not read")
	now = now.Add(2 * time.Hour)
	assert.False(t, sessionLeftPlan(session, subscriptions.ProviderClaude), "the record expires with its hold")
}
