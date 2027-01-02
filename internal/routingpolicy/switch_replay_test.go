package routingpolicy_test

import (
	"testing"
	"time"

	"weave-os/router/internal/router/sessionpin"
	"weave-os/router/internal/routingpolicy"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// repeatedPick is one agent thread on Opus whose classifier asks for the same pick
// on every turn, twenty seconds and two messages apart.
func repeatedPick(pick string, turns, promptTokens int) []routingpolicy.SwitchReplayTurn {
	session := make([]routingpolicy.SwitchReplayTurn, turns)
	for i := range session {
		session[i] = routingpolicy.SwitchReplayTurn{Selected: switchTestHigh, Input: routingpolicy.SwitchInput{
			Current: switchTestHigh, Fresh: pick, Now: switchTestNow.Add(time.Duration(i) * 20 * time.Second),
			EstimatedInputTokens: promptTokens, PromptTokens: promptTokens, MessageCount: 100 + 2*i,
		}}
	}
	return session
}

func TestReplayExposesADowngradeTheHorizonNeverTakes(t *testing.T) {
	session, err := routingpolicy.NewSwitchSession(repeatedPick(switchTestMid, 200, 200_000))
	require.NoError(t, err)

	ten := session.Replay(routingpolicy.DecideSwitch)
	assert.Zero(t, ten.Switches, "the classifier asked for the cheaper model 200 turns in a row")
	assert.True(t, ten.Benchmark.Exact)
	assert.Greater(t, ten.CostUSD, 1.5*ten.Benchmark.CostUSD)

	twentyFive := session.Replay(routingpolicy.SwitchHorizons{DowngradeTurns: 25, UpgradeTurns: 25}.Decide)
	assert.Equal(t, 1, twentyFive.Switches)
	assert.InDelta(t, 0, twentyFive.RegretUSD(), 1e-9)
}

func TestReplayFindsNoRegretWhenTheSessionEndsBeforeTheRewritePaysBack(t *testing.T) {
	session, err := routingpolicy.NewSwitchSession(repeatedPick(switchTestMid, 10, 200_000))
	require.NoError(t, err)

	assert.InDelta(t, 0, session.Replay(routingpolicy.DecideSwitch).RegretUSD(), 1e-9)
	assert.Positive(t, session.Replay(routingpolicy.SwitchHorizons{DowngradeTurns: 25, UpgradeTurns: 25}.Decide).RegretUSD())
}

func TestReplaySelectedFollowsTheLoggedModels(t *testing.T) {
	turns := repeatedPick(switchTestMid, 3, 50_000)
	turns[1].Selected = switchTestMid
	session, err := routingpolicy.NewSwitchSession(turns)
	require.NoError(t, err)

	served := session.ReplaySelected()
	assert.Equal(t, []string{switchTestHigh, switchTestMid, switchTestHigh}, served.Serves)
	assert.Equal(t, 2, served.Switches)
	assert.Zero(t, served.BelowPickTurns)
}

func TestReplayCountsTurnsServedBelowThePickedTier(t *testing.T) {
	turns := repeatedPick(switchTestHigh, 4, 50_000)
	turns[2].Selected = switchTestLow
	session, err := routingpolicy.NewSwitchSession(turns)
	require.NoError(t, err)

	assert.Equal(t, 1, session.ReplaySelected().BelowPickTurns)
}

func TestNewSwitchSessionRejectsSessionsItCannotPriceFairly(t *testing.T) {
	interleaved := repeatedPick(switchTestMid, 3, 50_000)
	interleaved[2].Input.MessageCount = 4
	trimmed := repeatedPick(switchTestMid, 3, 50_000)
	trimmed[2].Input.MessageCount, trimmed[2].Input.PrefixBroken = 4, true
	outOfOrder := repeatedPick(switchTestMid, 3, 50_000)
	outOfOrder[2].Input.Now = switchTestNow.Add(-time.Minute)
	sideRequest := repeatedPick(switchTestMid, 3, 50_000)
	sideRequest[1].Input.SideRequest = true
	incumbentFromAGap := repeatedPick(switchTestMid, 3, 50_000)
	incumbentFromAGap[2].Input.Current = switchTestUnknown
	cases := []struct {
		name  string
		turns []routingpolicy.SwitchReplayTurn
		want  error
	}{
		{"no turns", nil, routingpolicy.ErrSwitchReplayEmpty},
		{"message count drops without a trim", interleaved, routingpolicy.ErrSwitchReplayInterleaved},
		{"message count drops on a trim", trimmed, nil},
		{"time runs backwards", outOfOrder, routingpolicy.ErrSwitchReplayInterleaved},
		{"unpriced pick", repeatedPick(switchTestUnknown, 2, 50_000), routingpolicy.ErrSwitchReplayUnrated},
		{"unpriced incumbent from a turn the log skipped", incumbentFromAGap, routingpolicy.ErrSwitchReplayUnrated},
		{"side request", sideRequest, routingpolicy.ErrSwitchReplaySideRequest},
		{"too many turns", repeatedPick(switchTestMid, 10_000, 50_000), routingpolicy.ErrSwitchReplayTooLong},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			_, err := routingpolicy.NewSwitchSession(tc.turns)
			require.ErrorIs(t, err, tc.want)
		})
	}
}

func TestReplayHandsTheRuleTheCachesItsOwnServesLeftBehind(t *testing.T) {
	turns := repeatedPick(switchTestMid, 3, 50_000)
	for i := range turns {
		turns[i].Input.CacheWriteTTL = time.Hour
	}
	turns[2].Input.Now = turns[1].Input.Now.Add(2 * time.Hour)
	session, err := routingpolicy.NewSwitchSession(turns)
	require.NoError(t, err)

	var seen []routingpolicy.SwitchInput
	session.Replay(func(input routingpolicy.SwitchInput) routingpolicy.SwitchVerdict {
		seen = append(seen, input)
		return routingpolicy.SwitchVerdict{Serve: switchTestMid}
	})

	assert.Equal(t, switchTestHigh, seen[0].Current)
	assert.NotContains(t, seen[0].ModelCaches, switchTestMid)
	assert.Equal(t, switchTestMid, seen[1].Current)
	assert.Equal(t, sessionpin.ModelCacheState{
		ServedAt: turns[0].Input.Now, PromptTokens: 50_000, MessageCount: 100, WriteTTLSeconds: 3600,
	}, seen[1].ModelCaches[switchTestMid])
	assert.False(t, seen[1].CacheCold)
	assert.True(t, seen[2].CacheCold, "two idle hours outlive the cache")
}

func TestUpgradeHorizonDecidesWhenAColdDestinationIsWorthIt(t *testing.T) {
	input := routingpolicy.SwitchInput{
		Current: switchTestMid, Fresh: switchTestHigh, Now: switchTestNow,
		EstimatedInputTokens: 900_000, PromptTokens: 900_000, MessageCount: 600,
	}
	assert.False(t, routingpolicy.SwitchHorizons{DowngradeTurns: 200, UpgradeTurns: 25}.Decide(input).Switch)
	assert.True(t, routingpolicy.SwitchHorizons{DowngradeTurns: 1, UpgradeTurns: 200}.Decide(input).Switch)
}
