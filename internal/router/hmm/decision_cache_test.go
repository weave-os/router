package hmm_test

import (
	"math"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/stretchr/testify/require"

	"weave-os/router/internal/providers"
	"weave-os/router/internal/router"
	"weave-os/router/internal/router/continuity"
	"weave-os/router/internal/router/hmm"

	"weave-os/router/internal/router/sessionpin"
	"weave-os/router/internal/routingpolicy"
)

func TestRecordDecisionHistory_ProviderChangeCannotWarmTheNextTurn(t *testing.T) {
	for _, tc := range []struct {
		name, from, to string
		input, cached  int
		wantModel      string
	}{
		{"gateway_to_direct", providers.ProviderConcentrate, providers.ProviderAnthropic, 100000, 95000, stayModel},
		{"direct_to_gateway", providers.ProviderAnthropic, providers.ProviderConcentrate, 5000, 95000, stayModel},
		{"same_family", providers.ProviderConcentrateAnthropic, providers.ProviderAnthropic, 5000, 95000, stayModel},
		{"same_binding", providers.ProviderAnthropic, providers.ProviderAnthropic, 5000, 95000, otherModel},
	} {
		t.Run(tc.name, func(t *testing.T) {
			store := newHistoryPinStore()
			key := [sessionpin.SessionKeyLen]byte{23}
			row := historyRowKey{key, hmm.HistoryRole("")}
			cached := sessionpin.ModelCacheState{
				ServedAt: gateNow.Add(-time.Minute), PromptTokens: 100_000, MessageCount: 8, WriteTTLSeconds: 300,
			}
			store.pins[row] = sessionpin.Pin{
				ModelCaches: sessionpin.ModelCaches{otherModel: cached},
				Provider:    tc.from, Strategy: "hmm", LastServedModel: otherModel,
				LastTurnEndedAt: gateNow.Add(-time.Minute), LastInputTokens: tc.input,
				LastCachedReadTokens: tc.cached - 5000, LastCachedWriteTokens: 5000, LastOutputTokens: 10,
			}
			rows := historyRows(store, gateNow)
			usage := sessionpin.Usage{ServedProvider: tc.to, ServedModel: otherModel + ":high", EndedAt: gateNow}
			require.True(t, hmm.RecordDecisionHistory(t.Context(), rows, continuity.TurnHistoryRecord{
				SessionKey: key, InstallationID: uuid.New(), Usage: usage,
			}))
			prior := hmm.LoadHistory(t.Context(), rows, key, "")
			cfg := continuity.DefaultConfig().Planner
			cfg.CorrectedEconomics = true
			served := hmmGate().Serve(hmm.CostGateInput{
				Request:    router.Request{EnabledProviders: map[string]struct{}{tc.to: {}}},
				HMMHistory: prior, Fresh: router.Decision{Provider: tc.to, Model: stayModel},
				EstimatedInputTokens: 100_000, Planner: cfg, Now: gateNow.Add(time.Second),
			}, otherModel)
			require.True(t, served.Planner.ShadowComputed)
			require.Equal(t, tc.wantModel, served.Decision.Model)
			require.Equal(t, 100000, routingpolicy.PriorPromptTokens(prior))
			require.Equal(t, 10, prior.LastOutputTokens)
			if tc.from != tc.to {
				require.Zero(t, prior.LastCachedReadTokens)
				require.Zero(t, prior.LastCachedWriteTokens)
				require.Zero(t, served.Planner.EvictionCostUSD)
				require.Equal(t, sessionpin.ModelCaches{otherModel: cached}, prior.ModelCaches)
			} else {
				require.Equal(t, gateNow, prior.ModelCaches[otherModel].ServedAt)
			}
		})
	}
}

func TestRecordDecisionHistory_ProviderChangePreservesUsageCallback(t *testing.T) {
	store := newHistoryPinStore()
	key := [sessionpin.SessionKeyLen]byte{24}
	row := historyRowKey{key, hmm.HistoryRole("")}
	store.pins[row] = sessionpin.Pin{
		Provider: providers.ProviderAnthropic, Strategy: "hmm", LastServedModel: otherModel,
		LastInputTokens: math.MaxInt32, LastCachedWriteTokens: 100, LastTurnEndedAt: gateNow.Add(-time.Minute),
	}
	rows := historyRows(store, gateNow)
	usage := sessionpin.Usage{ServedProvider: providers.ProviderConcentrate, ServedModel: otherModel, EndedAt: gateNow}
	require.True(t, hmm.RecordDecisionHistory(t.Context(), rows, continuity.TurnHistoryRecord{
		SessionKey: key, InstallationID: uuid.New(), Usage: usage,
	}))
	require.Equal(t, math.MaxInt32, store.usage[0].InputTokens)
	require.Zero(t, store.usage[0].CachedWriteTokens)
	rows = historyRows(store, gateNow.Add(time.Second))
	usage.InputTokens, usage.CachedReadTokens, usage.PromptTokens = 8000, 7000, 8000
	applied, err := hmm.RecordRouteUsage(t.Context(), rows, continuity.RouteUsageRecord{
		SessionKey: key, DecidedModel: otherModel, DecidedAt: gateNow, Usage: usage,
	})
	require.NoError(t, err)
	require.True(t, applied)
	require.Equal(t, gateNow.Add(time.Second), store.pins[row].ModelCaches[otherModel].ServedAt)
	require.Equal(t, 7000, store.pins[row].LastCachedReadTokens)
	require.Equal(t, 8000, routingpolicy.PriorPromptTokens(store.pins[row]))
}
