package routingpolicy_test

import (
	"context"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"weave-os/router/internal/providers"
	"weave-os/router/internal/router"
	"weave-os/router/internal/router/continuity"
	"weave-os/router/internal/router/escalation"
	"weave-os/router/internal/router/escalation/floor"
	"weave-os/router/internal/router/sessionpin"
	"weave-os/router/internal/routingpolicy"
)

type fixedEscalationScorer struct {
	decision router.Decision
}

func (s fixedEscalationScorer) Route(context.Context, router.Request) (router.Decision, error) {
	return s.decision, nil
}

type stubEscalationPinFacts struct {
	continuity.DecisionFacts
}

func (stubEscalationPinFacts) PinStateOf(sessionpin.Pin) continuity.PinState {
	return continuity.PinState{PolicyGroup: string(escalation.High)}
}

func TestRouteEscalatedPersistsSessionPinWhenFloorRoutingApplied(t *testing.T) {
	now := time.Date(2026, 12, 14, 19, 0, 0, 0, time.UTC)
	store := newMemPinStore()
	pins := routingpolicy.NewSessionPins(store, func() time.Time { return now }, router.StrategyHMMEmbedding)
	installationID := uuid.MustParse("00000000-0000-4000-8000-000000000001")
	const role = "default_high"
	escalated := router.Decision{
		Model:    "claude-opus-4-8",
		Provider: providers.ProviderAnthropic,
		Reason:   "hmm_policy",
		Metadata: &router.RoutingMetadata{
			Strategy: string(router.StrategyHMMEmbedding),
			Escalation: &escalation.Decision{
				Baseline:    escalation.Low,
				Effective:   escalation.High,
				Outcome:     escalation.OutcomeFloor,
				Constrained: true,
			},
		},
	}

	turn := routingpolicy.SessionTurn{
		Strategy:       router.StrategyHMMEmbedding,
		InstallationID: installationID,
		Pins:           pins,
		Ports:          continuity.StrategyPorts{Facts: stubEscalationPinFacts{}},
		Scorer:         fixedEscalationScorer{decision: escalated},
		Now:            func() time.Time { return now },
	}
	res := routingpolicy.TurnRoute{
		InstallationID: installationID,
		Strategy:       router.StrategyHMMEmbedding,
		SessionKey:     sessionKey,
		PinRole:        role,
	}

	got, err := turn.RouteEscalated(context.Background(), floor.New(nil, nil), floor.Facts{}, res)
	require.NoError(t, err)
	assert.Equal(t, escalated.Model, got.Decision.Model)

	stored, active := pins.Load(context.Background(), sessionKey, role)
	require.True(t, active, "escalated floor turn must persist an active session pin")
	assert.Equal(t, escalated.Model, stored.Model)
	assert.Equal(t, escalated.Provider, stored.Provider)
	assert.Equal(t, 1, stored.TurnCount)

	// A subsequent escalated turn on the same model refreshes the existing pin,
	// extending PinnedUntil while preserving its last-turn token and served-model fields.
	now = now.Add(time.Minute)
	stored.LastInputTokens = 4200
	stored.LastServedModel = "gpt-5.6-sol"
	turn.Pin = stored
	turn.PinFound = true
	turn.Request.Escalation = &escalation.Constraint{Floor: escalation.High}
	got, err = turn.RouteEscalated(context.Background(), floor.New(nil, nil), floor.Facts{}, res)
	require.NoError(t, err)
	assert.Equal(t, escalated.Model, got.Decision.Model)

	refreshed, active := pins.Load(context.Background(), sessionKey, role)
	require.True(t, active)
	assert.Equal(t, escalated.Model, refreshed.Model)
	assert.True(t, refreshed.PinnedUntil.After(stored.PinnedUntil))
	assert.Equal(t, 4200, refreshed.LastInputTokens)
	assert.Equal(t, "gpt-5.6-sol", refreshed.LastServedModel)

	escalated.Model = "moonshotai/kimi-k3.1"
	escalated.Provider = providers.ProviderFireworks
	escalated.Metadata.Escalation = &escalation.Decision{
		Effective: escalation.Maximum, Outcome: escalation.OutcomePromoted,
		Constrained: true,
	}
	escalated.Metadata.SelectionTrace = &router.SelectionTrace{OverrideReason: router.SelectionOverrideEscalation}
	turn.Scorer = fixedEscalationScorer{decision: escalated}
	turn.Request.Escalation = &escalation.Constraint{Escalate: true}
	got, err = turn.RouteEscalated(context.Background(), floor.New(nil, nil), floor.Facts{}, res)
	require.NoError(t, err)
	require.Equal(t, escalated.Model, got.Decision.Model)
	after, active := pins.Load(context.Background(), sessionKey, role)
	require.True(t, active)
	assert.Equal(t, refreshed, after)
}
