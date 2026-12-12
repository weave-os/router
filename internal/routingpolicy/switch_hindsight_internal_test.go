package routingpolicy

import (
	"math"
	"math/rand/v2"
	"testing"
	"time"

	"weave-os/router/internal/router/catalog"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

type seededChoices struct{ *rand.PCG }

func (c seededChoices) IntN(n int) int { return int(c.Uint64() % uint64(n)) }

var replayTestModels = []string{"claude-haiku-5-5", "claude-sonnet-5-5", "claude-opus-5-5", "gpt-6.1-sol"}

// randomSwitchSession mixes everything that moves a turn's price: prompt growth,
// trims, idle gaps past the cache TTL, long tool loops and changing picks.
func randomSwitchSession(rng seededChoices, turns int) []SwitchReplayTurn {
	now := time.Date(2026, 1, 2, 12, 0, 0, 0, time.UTC)
	tokens, messages := 5_000+rng.IntN(400_000), 1+rng.IntN(40)
	session := make([]SwitchReplayTurn, turns)
	pick := replayTestModels[rng.IntN(len(replayTestModels))]
	for i := range session {
		if rng.IntN(3) == 0 {
			pick = replayTestModels[rng.IntN(len(replayTestModels))]
		}
		broken := i > 0 && rng.IntN(8) == 0
		if broken {
			tokens, messages = tokens/2, messages/2
		}
		session[i] = SwitchReplayTurn{
			Selected: replayTestModels[rng.IntN(len(replayTestModels))],
			Input: SwitchInput{
				Fresh: pick, Now: now, EstimatedInputTokens: tokens, PromptTokens: tokens * 9 / 10,
				MessageCount: messages, UserPrompt: rng.IntN(4) == 0, PrefixBroken: broken,
				UpgradeConfidenceLow: rng.IntN(5) == 0,
				CacheWriteTTL:        []time.Duration{0, 5 * time.Minute, time.Hour}[rng.IntN(3)],
			},
		}
		now = now.Add([]time.Duration{20 * time.Second, 3 * time.Minute, 20 * time.Minute, 2 * time.Hour}[rng.IntN(4)])
		tokens += rng.IntN(20_000)
		messages += rng.IntN(26)
	}
	session[0].Input.Current = replayTestModels[rng.IntN(len(replayTestModels))]
	return session
}

func everyScheduleCheapestUSD(s *SwitchSession, floor []catalog.Tier, turn int, last []int) float64 {
	if turn == len(s.turns) {
		return 0
	}
	best := math.Inf(1)
	for model := range s.models {
		if s.offeredFrom[model] > turn || s.tiers[model] < floor[turn] {
			continue
		}
		after := append([]int(nil), last...)
		after[model] = turn
		best = min(best, s.serveUSD(turn, model, last[model])+everyScheduleCheapestUSD(s, floor, turn+1, after))
	}
	return best
}

func TestBenchmarkMatchesEnumeratingEverySchedule(t *testing.T) {
	rng := seededChoices{rand.NewPCG(1, 2)}
	for range 300 {
		session, err := NewSwitchSession(randomSwitchSession(rng, 2+rng.IntN(7)))
		require.NoError(t, err)
		replay := session.Replay(DecideSwitch)
		floor := make([]catalog.Tier, len(session.turns))
		for turn, served := range replay.Serves {
			floor[turn] = min(catalog.TierFor(session.turns[turn].Input.Fresh), catalog.TierFor(served))
		}
		require.True(t, replay.Benchmark.Exact)
		assert.InDelta(t, everyScheduleCheapestUSD(session, floor, 0, session.nothingServed()), replay.Benchmark.CostUSD, 1e-9)
	}
}

func TestNoRuleBeatsItsBenchmark(t *testing.T) {
	rng := seededChoices{rand.NewPCG(3, 4)}
	followPick := func(input SwitchInput) SwitchVerdict { return SwitchVerdict{Serve: input.Fresh} }
	for range 200 {
		session, err := NewSwitchSession(randomSwitchSession(rng, 5+rng.IntN(40)))
		require.NoError(t, err)
		for name, replay := range map[string]SwitchReplay{
			"cost_gate_selection": session.ReplaySelected(),
			"follow pick":         session.Replay(followPick),
			"horizon 10/25":       session.Replay(DecideSwitch),
			"horizon 100/25":      session.Replay(SwitchHorizons{DowngradeTurns: 100, UpgradeTurns: 25}.Decide),
		} {
			assert.GreaterOrEqual(t, replay.RegretUSD(), 0.0, name)
			assert.Positive(t, replay.Benchmark.CostUSD, name)
		}
	}
}

// The replay rebuilds DecideSwitch's inputs turn by turn, so a one-turn session must
// price the served turn exactly as the live shadow's economics do.
func TestReplayPricesTheMoveTheShadowPriced(t *testing.T) {
	now := time.Date(2026, 1, 2, 12, 0, 0, 0, time.UTC)
	for name, cold := range map[string]bool{"warm incumbent": false, "cold incumbent": true} {
		t.Run(name, func(t *testing.T) {
			input := SwitchInput{
				Current: "claude-opus-5-5", Fresh: "claude-sonnet-5-5", Now: now, CacheCold: cold, CacheWriteTTL: time.Hour,
				EstimatedInputTokens: 200_000, PromptTokens: 199_000, MessageCount: 80,
			}
			session, err := NewSwitchSession([]SwitchReplayTurn{{Input: input, Selected: "claude-opus-5-5"}})
			require.NoError(t, err)
			stay := session.ReplaySelected().CostUSD
			move := session.Replay(func(in SwitchInput) SwitchVerdict {
				assert.Equal(t, cold, in.CacheCold)
				return SwitchVerdict{Serve: in.Fresh}
			}).CostUSD
			economics := DecideSwitch(input).Economics
			perTurn := economics.MoveValueUSD / float64(economics.HorizonTurns)
			assert.InDelta(t, economics.EvictionUSD-perTurn, move-stay, 1e-6)
		})
	}
}

func TestBenchmarkPastItsStateBudgetIsStillALowerBound(t *testing.T) {
	rng := seededChoices{rand.NewPCG(5, 6)}
	bounded := 0
	for range 50 {
		session, err := NewSwitchSession(randomSwitchSession(rng, 30))
		require.NoError(t, err)
		exact := session.Replay(DecideSwitch).Benchmark
		require.True(t, exact.Exact)
		session.maxHindsightStates = 3
		limited := session.Replay(DecideSwitch).Benchmark
		if !limited.Exact {
			bounded++
		}
		assert.LessOrEqual(t, limited.CostUSD, exact.CostUSD+1e-9)
	}
	assert.Positive(t, bounded)
}
