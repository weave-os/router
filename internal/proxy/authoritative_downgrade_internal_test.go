package proxy

import (
	"context"
	"net/http"
	"testing"
	"time"
	"weave-os/router/internal/routingpolicy"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"weave-os/router/internal/dispatch"
	"weave-os/router/internal/providers"
	"weave-os/router/internal/router"
	"weave-os/router/internal/router/hmm"
	"weave-os/router/internal/router/policy"
	"weave-os/router/internal/router/sessionpin"
	"weave-os/router/internal/translate"
)

const authoritativeDowngradeStrategy = router.StrategyHMMEmbedding

var authoritativeDowngradeBody = []byte(
	`{"model":"claude-opus-4-8","messages":[{"role":"user","content":"fix the failing test"}]}`,
)

// authoritativeDowngradeService wires an authoritative policy whose fresh pick
// is fixed, over a pin store seeded with pin.
func authoritativeDowngradeService(store *stubPinStore, fresh router.Decision) *Service {
	return withHMMPorts(NewService(
		nil,
		dispatch.NewClients(nil),
		nil,
		store,
		false,
		providers.ProviderAnthropic,
		"claude-haiku-4-5",
		nil)).
		WithPolicyStrategy(policy.StrategySpec{
			Strategy: authoritativeDowngradeStrategy,
			Router:   &authoritativeTestRouter{decision: fresh},
			Capabilities: policy.Capabilities{
				SchemaVersion:                 policy.SchemaVersionV1,
				AuthoritativePerTurnSelection: true,
			},
		})
}

func runAuthoritativeDowngradeTurn(t *testing.T, svc *Service) routingpolicy.TurnRoute {
	t.Helper()
	env, err := translate.ParseAnthropic(authoritativeDowngradeBody)
	require.NoError(t, err)
	features := env.RoutingFeatures()

	result, err := svc.runTurnLoop(
		router.WithStrategy(context.Background(), authoritativeDowngradeStrategy),
		env,
		features, testTurnRequest(
			router.WithStrategy(context.Background(), authoritativeDowngradeStrategy), "api-key", uuid.New()),

		"",
		http.Header{},
		router.Request{
			RequestedModel:       features.Model,
			ConversationMessages: conversationMessagesForRouting(env),
		})

	require.NoError(t, err)
	assert.True(t, result.AuthoritativePerTurn)
	return result
}

func authoritativeDowngradePin(model string, votes int) sessionpin.Pin {
	return sessionpin.Pin{
		Provider:                  providers.ProviderAnthropic,
		Model:                     model,
		Reason:                    "hmm_policy(classifier 'maximum' (p=0.95))",
		PinnedUntil:               time.Now().Add(time.Hour),
		ConsecutiveDowngradeVotes: votes,
	}
}

func TestAuthoritativeDowngradeGuards(t *testing.T) {
	cheapFresh := router.Decision{
		Provider: providers.ProviderAnthropic,
		Model:    "claude-haiku-4-5",
		Reason:   "hmm_policy(classifier 'fast' (p=0.30))",
		Metadata: &router.RoutingMetadata{ChosenScore: 0.3},
	}
	confidentCheapFresh := router.Decision{
		Provider: providers.ProviderAnthropic,
		Model:    "claude-haiku-4-5",
		Reason:   "hmm_policy(classifier 'fast' (p=0.90))",
		Metadata: &router.RoutingMetadata{ChosenScore: 0.9},
	}
	cheapUpgradeFresh := router.Decision{
		Provider: providers.ProviderAnthropic,
		Model:    "claude-opus-4-8",
		Reason:   "hmm_policy(classifier 'maximum' (p=0.95))",
		Metadata: &router.RoutingMetadata{ChosenScore: 0.95},
	}

	tests := []struct {
		name            string
		pinModel        string
		priorVotes      int
		hysteresisTurns int
		downgradeGate   bool
		fresh           router.Decision
		wantModel       string
		wantSticky      bool
		wantTier        string
		wantVotes       int
		wantShadow      routingpolicy.DowngradeGuardShadow
	}{
		{
			name:       "both levers off downgrades on the first vote",
			pinModel:   "claude-opus-4-8",
			fresh:      cheapFresh,
			wantModel:  "claude-haiku-4-5",
			wantTier:   "authoritative_per_turn",
			wantVotes:  0,
			wantShadow: routingpolicy.DowngradeGuardShadow{Served: true, Votes: 1, HysteresisWouldHold: true, ConfidenceWouldHold: true},
		},
		{
			name:            "first vote under hysteresis keeps the pin",
			pinModel:        "claude-opus-4-8",
			hysteresisTurns: 3,
			fresh:           cheapFresh,
			wantModel:       "claude-opus-4-8",
			wantSticky:      true,
			wantTier:        "authoritative_hmm_downgrade_hysteresis",
			wantVotes:       1,
		},
		{
			name:            "final vote under hysteresis serves fresh and clears the run",
			pinModel:        "claude-opus-4-8",
			priorVotes:      2,
			hysteresisTurns: 3,
			fresh:           cheapFresh,
			wantModel:       "claude-haiku-4-5",
			wantTier:        "authoritative_per_turn",
			wantVotes:       0,
			wantShadow:      routingpolicy.DowngradeGuardShadow{Served: true, Votes: 3, ConfidenceWouldHold: true},
		},
		{
			name:            "upgrade proposal ignores hysteresis and clears the run",
			pinModel:        "claude-haiku-4-5",
			priorVotes:      2,
			hysteresisTurns: 3,
			fresh:           cheapUpgradeFresh,
			wantModel:       "claude-opus-4-8",
			wantTier:        "authoritative_per_turn",
			wantVotes:       0,
		},
		{
			name:          "low-confidence downgrade keeps the pin without voting",
			pinModel:      "claude-opus-4-8",
			priorVotes:    1,
			downgradeGate: true,
			fresh:         cheapFresh,
			wantModel:     "claude-opus-4-8",
			wantSticky:    true,
			wantTier:      "authoritative_hmm_downgrade_confidence_low",
			wantVotes:     1,
		},
		{
			name:            "low-confidence downgrade is dropped before hysteresis counts it",
			pinModel:        "claude-opus-4-8",
			priorVotes:      2,
			hysteresisTurns: 3,
			downgradeGate:   true,
			fresh:           cheapFresh,
			wantModel:       "claude-opus-4-8",
			wantSticky:      true,
			wantTier:        "authoritative_hmm_downgrade_confidence_low",
			wantVotes:       2,
		},
		{
			name:          "confident downgrade clears the gate",
			pinModel:      "claude-opus-4-8",
			downgradeGate: true,
			fresh:         confidentCheapFresh,
			wantModel:     "claude-haiku-4-5",
			wantTier:      "authoritative_per_turn",
			wantVotes:     0,
			wantShadow:    routingpolicy.DowngradeGuardShadow{Served: true, Votes: 1, HysteresisWouldHold: true},
		},
		{
			name:            "confident downgrade still serves its hysteresis sentence",
			pinModel:        "claude-opus-4-8",
			hysteresisTurns: 3,
			downgradeGate:   true,
			fresh:           confidentCheapFresh,
			wantModel:       "claude-opus-4-8",
			wantSticky:      true,
			wantTier:        "authoritative_hmm_downgrade_hysteresis",
			wantVotes:       1,
		},
	}

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			store := &stubPinStore{getFound: true, getPin: authoritativeDowngradePin(test.pinModel, test.priorVotes)}
			svc := authoritativeDowngradeService(store, test.fresh).
				EditHMMConfig(func(c *hmm.Config) {
					c.DowngradeGate = test.downgradeGate
					c.DowngradeHysteresisTurns = test.hysteresisTurns
					c.DowngradeHysteresisShadowTurns = 2
				})

			result := runAuthoritativeDowngradeTurn(t, svc)

			assert.Equal(t, test.wantModel, result.Decision.Model)
			assert.Equal(t, test.wantSticky, result.StickyHit)
			assert.Equal(t, test.wantTier, result.PinTier)
			assert.Equal(t, test.wantShadow, result.DowngradeShadow)
			require.Len(t, store.upserts, 1)
			assert.Equal(t, test.wantModel, store.upserts[0].Model)
			assert.Equal(t, test.wantVotes, store.upserts[0].ConsecutiveDowngradeVotes)
		})
	}
}

// TestAuthoritativeDowngradeShadow pins down the counterfactual with both
// levers off: the served decision never moves, the shadow only reports what
// the guards would have done at the shadow threshold.
func TestAuthoritativeDowngradeShadow(t *testing.T) {
	cheapFresh := router.Decision{
		Provider: providers.ProviderAnthropic,
		Model:    "claude-haiku-4-5",
		Reason:   "hmm_policy(classifier 'fast' (p=0.30))",
		Metadata: &router.RoutingMetadata{ChosenScore: 0.3},
	}
	confidentCheapFresh := router.Decision{
		Provider: providers.ProviderAnthropic,
		Model:    "claude-haiku-4-5",
		Reason:   "hmm_policy(classifier 'fast' (p=0.90))",
		Metadata: &router.RoutingMetadata{ChosenScore: 0.9},
	}
	unscoredCheapFresh := router.Decision{
		Provider: providers.ProviderAnthropic,
		Model:    "claude-haiku-4-5",
		Reason:   "hmm_policy(classifier 'fast')",
	}
	upgradeFresh := router.Decision{
		Provider: providers.ProviderAnthropic,
		Model:    "claude-opus-4-8",
		Reason:   "hmm_policy(classifier 'maximum' (p=0.95))",
		Metadata: &router.RoutingMetadata{ChosenScore: 0.95},
	}

	tests := []struct {
		name        string
		pinModel    string
		shadowTurns int
		fresh       router.Decision
		wantShadow  routingpolicy.DowngradeGuardShadow
	}{
		{
			name:        "unconfident first vote would be held by both guards",
			pinModel:    "claude-opus-4-8",
			shadowTurns: 2,
			fresh:       cheapFresh,
			wantShadow:  routingpolicy.DowngradeGuardShadow{Served: true, Votes: 1, HysteresisWouldHold: true, ConfidenceWouldHold: true},
		},
		{
			name:        "confident first vote would be held by hysteresis only",
			pinModel:    "claude-opus-4-8",
			shadowTurns: 2,
			fresh:       confidentCheapFresh,
			wantShadow:  routingpolicy.DowngradeGuardShadow{Served: true, Votes: 1, HysteresisWouldHold: true},
		},
		{
			name:        "unscored downgrade is not confidence-gated",
			pinModel:    "claude-opus-4-8",
			shadowTurns: 2,
			fresh:       unscoredCheapFresh,
			wantShadow:  routingpolicy.DowngradeGuardShadow{Served: true, Votes: 1, HysteresisWouldHold: true},
		},
		{
			name:        "shadow threshold of one never holds",
			pinModel:    "claude-opus-4-8",
			shadowTurns: 1,
			fresh:       confidentCheapFresh,
			wantShadow:  routingpolicy.DowngradeGuardShadow{Served: true, Votes: 1},
		},
		{
			name:       "shadow disabled still marks the served downgrade",
			pinModel:   "claude-opus-4-8",
			fresh:      cheapFresh,
			wantShadow: routingpolicy.DowngradeGuardShadow{Served: true, Votes: 1, ConfidenceWouldHold: true},
		},
		{
			name:        "upgrade is not a downgrade",
			pinModel:    "claude-haiku-4-5",
			shadowTurns: 2,
			fresh:       upgradeFresh,
		},
		{
			name:        "same model is not a downgrade",
			pinModel:    "claude-haiku-4-5",
			shadowTurns: 2,
			fresh:       cheapFresh,
		},
	}

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			store := newStubPinStore()
			store.getFound = true
			store.getPin = authoritativeDowngradePin(test.pinModel, 0)
			svc := authoritativeDowngradeService(store, test.fresh).
				EditHMMConfig(func(c *hmm.Config) {
					c.DowngradeGate = false
					c.DowngradeHysteresisTurns = 0
					c.DowngradeHysteresisShadowTurns = test.shadowTurns
				})

			result := runAuthoritativeDowngradeTurn(t, svc)

			assert.Equal(t, test.fresh.Model, result.Decision.Model)
			assert.False(t, result.StickyHit)
			assert.Equal(t, "authoritative_per_turn", result.PinTier)
			assert.Equal(t, test.wantShadow, result.DowngradeShadow)
			require.Len(t, store.upserts, 1)
			assert.Equal(t, 0, store.upserts[0].ConsecutiveDowngradeVotes)
		})
	}
}

func TestDowngradeShadowLogFields(t *testing.T) {
	assert.Equal(t,
		[]any{
			"authoritative_downgrade_served", false,
			"downgrade_votes", 0,
			"downgrade_shadow_hysteresis_would_hold", false,
			"downgrade_shadow_confidence_would_hold", false,
		},
		downgradeShadowLogFields(routingpolicy.TurnRoute{}))
	assert.Equal(t,
		[]any{
			"authoritative_downgrade_served", true,
			"downgrade_votes", 1,
			"downgrade_shadow_hysteresis_would_hold", true,
			"downgrade_shadow_confidence_would_hold", false,
		},
		downgradeShadowLogFields(routingpolicy.TurnRoute{DowngradeShadow: routingpolicy.DowngradeGuardShadow{Served: true, Votes: 1, HysteresisWouldHold: true}}))
}

// TestAuthoritativeDowngradeHysteresisAcrossTurns walks the persisted counter
// through a run of cheaper votes broken by a confirming turn, which is the
// pattern the flag exists to suppress.
func TestAuthoritativeDowngradeHysteresisAcrossTurns(t *testing.T) {
	cheaper := router.Decision{
		Provider: providers.ProviderAnthropic,
		Model:    "claude-haiku-4-5",
		Reason:   "hmm_policy(classifier 'fast' (p=0.80))",
		Metadata: &router.RoutingMetadata{ChosenScore: 0.8},
	}
	confirming := router.Decision{
		Provider: providers.ProviderAnthropic,
		Model:    "claude-opus-4-8",
		Reason:   "hmm_policy(classifier 'maximum' (p=0.95))",
		Metadata: &router.RoutingMetadata{ChosenScore: 0.95},
	}

	turns := []struct {
		fresh     router.Decision
		wantModel string
		wantTier  string
		wantVotes int
	}{
		{fresh: cheaper, wantModel: "claude-opus-4-8", wantTier: "authoritative_hmm_downgrade_hysteresis", wantVotes: 1},
		{fresh: cheaper, wantModel: "claude-opus-4-8", wantTier: "authoritative_hmm_downgrade_hysteresis", wantVotes: 2},
		{fresh: confirming, wantModel: "claude-opus-4-8", wantTier: "authoritative_per_turn", wantVotes: 0},
		{fresh: cheaper, wantModel: "claude-opus-4-8", wantTier: "authoritative_hmm_downgrade_hysteresis", wantVotes: 1},
		{fresh: cheaper, wantModel: "claude-opus-4-8", wantTier: "authoritative_hmm_downgrade_hysteresis", wantVotes: 2},
		{fresh: cheaper, wantModel: "claude-haiku-4-5", wantTier: "authoritative_per_turn", wantVotes: 0},
	}

	pin := authoritativeDowngradePin("claude-opus-4-8", 0)
	for i, turn := range turns {
		store := newStubPinStore()
		store.getFound = true
		store.getPin = pin
		svc := authoritativeDowngradeService(store, turn.fresh).EditHMMConfig(func(c *hmm.Config) { c.DowngradeHysteresisTurns = 3 })

		result := runAuthoritativeDowngradeTurn(t, svc)

		assert.Equal(t, turn.wantModel, result.Decision.Model, "turn %d model", i+1)
		assert.Equal(t, turn.wantTier, result.PinTier, "turn %d tier", i+1)
		require.Len(t, store.upserts, 1)
		assert.Equal(t, turn.wantVotes, store.upserts[0].ConsecutiveDowngradeVotes, "turn %d votes", i+1)

		pin = store.upserts[0]
		pin.PinnedUntil = time.Now().Add(time.Hour)
	}
}

func TestAuthoritativeDowngradeDefaultHysteresisHoldsSingleVote(t *testing.T) {
	cheaper := router.Decision{
		Provider: providers.ProviderAnthropic,
		Model:    "claude-haiku-4-5",
		Reason:   "hmm_policy:tool_execution(classifier 'low' (p=0.80))",
		Metadata: &router.RoutingMetadata{ChosenScore: 0.8},
	}

	pin := authoritativeDowngradePin("claude-opus-4-8", 0)
	for i, want := range []struct {
		model string
		tier  string
		votes int
	}{
		{model: "claude-opus-4-8", tier: "authoritative_hmm_downgrade_hysteresis", votes: 1},
		{model: "claude-haiku-4-5", tier: "authoritative_per_turn", votes: 0},
	} {
		store := newStubPinStore()
		store.getFound = true
		store.getPin = pin
		svc := authoritativeDowngradeService(store, cheaper)

		result := runAuthoritativeDowngradeTurn(t, svc)

		assert.Equal(t, want.model, result.Decision.Model, "turn %d model", i+1)
		assert.Equal(t, want.tier, result.PinTier, "turn %d tier", i+1)
		require.Len(t, store.upserts, 1)
		assert.Equal(t, want.votes, store.upserts[0].ConsecutiveDowngradeVotes, "turn %d votes", i+1)

		pin = store.upserts[0]
		pin.PinnedUntil = time.Now().Add(time.Hour)
	}
}
