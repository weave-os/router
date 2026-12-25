package routingpolicy_test

import (
	"testing"
	"time"

	"weave-os/router/internal/router/sessionpin"
	"weave-os/router/internal/routingpolicy"

	"github.com/stretchr/testify/assert"
)

var switchTestNow = time.Date(2026, 11, 20, 12, 0, 0, 0, time.UTC)

const (
	switchTestLow     = "claude-haiku-5-5"
	switchTestMid     = "claude-sonnet-5-5"
	switchTestHigh    = "claude-opus-5-5"
	switchTestUnknown = "synthetic-unpriced-model"

	switchTestPrefixCached = "gpt-6.1-sol"
)

func TestDecideSwitch(t *testing.T) {
	cases := []struct {
		name   string
		input  routingpolicy.SwitchInput
		serve  string
		reason routingpolicy.SwitchReason
	}{
		{"first turn serves the pick", routingpolicy.SwitchInput{Fresh: switchTestHigh}, switchTestHigh, routingpolicy.SwitchReasonFirstTurn},
		{"same model stays", routingpolicy.SwitchInput{Current: switchTestMid, Fresh: switchTestMid}, switchTestMid, routingpolicy.SwitchReasonSameModel},
		{"unpriced current model serves the pick", routingpolicy.SwitchInput{Current: switchTestUnknown, Fresh: switchTestHigh}, switchTestHigh, routingpolicy.SwitchReasonCurrentUnavailable},
		{"unpriced pick stays", routingpolicy.SwitchInput{Current: switchTestMid, Fresh: switchTestUnknown}, switchTestMid, routingpolicy.SwitchReasonPricingMissing},
		{"cheaper pick on a small prompt moves", routingpolicy.SwitchInput{Current: switchTestHigh, Fresh: switchTestLow}, switchTestLow, routingpolicy.SwitchReasonDowngrade},
		{"pricier pick on a small prompt moves", routingpolicy.SwitchInput{Current: switchTestLow, Fresh: switchTestHigh}, switchTestHigh, routingpolicy.SwitchReasonUpgrade},
		{"pricier pick on a cold cache moves", routingpolicy.SwitchInput{Current: switchTestLow, Fresh: switchTestHigh, CacheCold: true}, switchTestHigh, routingpolicy.SwitchReasonUpgrade},
		{"pricier pick on a broken prefix moves", routingpolicy.SwitchInput{Current: switchTestLow, Fresh: switchTestHigh, PrefixBroken: true}, switchTestHigh, routingpolicy.SwitchReasonUpgrade},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			tc.input.EstimatedInputTokens = 10_000
			tc.input.Now = switchTestNow
			verdict := routingpolicy.DecideSwitch(tc.input)
			assert.Equal(t, tc.serve, verdict.Serve)
			assert.Equal(t, tc.reason, verdict.Reason)
			assert.Equal(t, tc.serve != tc.input.Current, verdict.Switch)
		})
	}
}

func TestDecideSwitchPricesTheRewriteOfALargePrompt(t *testing.T) {
	const largePrompt = 600_000
	cases := []struct {
		name   string
		input  routingpolicy.SwitchInput
		serve  string
		reason routingpolicy.SwitchReason
	}{
		{"side request is served on the fresh pick without moving the session", routingpolicy.SwitchInput{Current: switchTestMid, Fresh: switchTestLow, SideRequest: true}, switchTestLow, routingpolicy.SwitchReasonSideRequest},
		{"downgrade into an unseen destination holds while the current cache is warm", routingpolicy.SwitchInput{Current: switchTestHigh, Fresh: switchTestMid}, switchTestHigh, routingpolicy.SwitchReasonDowngradePending},
		{"downgrade to a model served last turn moves", routingpolicy.SwitchInput{Current: switchTestMid, Fresh: switchTestLow, MessageCount: 100, ModelCaches: sessionpin.ModelCaches{switchTestLow: {ServedAt: switchTestNow.Add(-20 * time.Second), PromptTokens: 599_000, MessageCount: 98}}}, switchTestLow, routingpolicy.SwitchReasonDowngrade},
		{"cold downgrade moves", routingpolicy.SwitchInput{Current: switchTestHigh, Fresh: switchTestMid, CacheCold: true}, switchTestMid, routingpolicy.SwitchReasonDowngrade},
		{"broken prefix downgrade moves", routingpolicy.SwitchInput{Current: switchTestHigh, Fresh: switchTestMid, PrefixBroken: true}, switchTestMid, routingpolicy.SwitchReasonDowngrade},
		{"cold upgrade moves", routingpolicy.SwitchInput{Current: switchTestMid, Fresh: switchTestHigh, CacheCold: true}, switchTestHigh, routingpolicy.SwitchReasonUpgrade},
		{"broken prefix upgrade moves", routingpolicy.SwitchInput{Current: switchTestMid, Fresh: switchTestHigh, PrefixBroken: true}, switchTestHigh, routingpolicy.SwitchReasonUpgrade},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			tc.input.EstimatedInputTokens = 80_000
			tc.input.PromptTokens = largePrompt
			tc.input.Now = switchTestNow
			verdict := routingpolicy.DecideSwitch(tc.input)
			assert.Equal(t, tc.serve, verdict.Serve)
			assert.Equal(t, tc.reason, verdict.Reason)
			assert.Equal(t, tc.serve != tc.input.Current && !tc.input.SideRequest, verdict.Switch)
		})
	}
}

func TestDecideSwitchHoldsAnUpgradeTheHMMGateIsNotConfidentIn(t *testing.T) {
	cases := []struct {
		name   string
		input  routingpolicy.SwitchInput
		serve  string
		reason routingpolicy.SwitchReason
	}{
		{"low-confidence upgrade holds", routingpolicy.SwitchInput{Current: switchTestLow, Fresh: switchTestHigh, UpgradeConfidence: 0.3, UpgradeConfidenceLow: true}, switchTestLow, routingpolicy.SwitchReasonUpgradeConfidenceLow},
		{"low-confidence upgrade on a cold cache holds", routingpolicy.SwitchInput{Current: switchTestLow, Fresh: switchTestHigh, CacheCold: true, UpgradeConfidenceLow: true}, switchTestLow, routingpolicy.SwitchReasonUpgradeConfidenceLow},
		{"confident upgrade moves", routingpolicy.SwitchInput{Current: switchTestLow, Fresh: switchTestHigh, UpgradeConfidence: 0.8}, switchTestHigh, routingpolicy.SwitchReasonUpgrade},
		{"low confidence does not hold a downgrade", routingpolicy.SwitchInput{Current: switchTestHigh, Fresh: switchTestLow, UpgradeConfidence: 0.3, UpgradeConfidenceLow: true}, switchTestLow, routingpolicy.SwitchReasonDowngrade},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			tc.input.EstimatedInputTokens = 10_000
			tc.input.Now = switchTestNow
			verdict := routingpolicy.DecideSwitch(tc.input)
			assert.Equal(t, tc.serve, verdict.Serve)
			assert.Equal(t, tc.reason, verdict.Reason)
			assert.Equal(t, tc.serve != tc.input.Current, verdict.Switch)
			assert.True(t, verdict.Economics.Priced)
		})
	}
}

// Parallel threads of one session (for example agent sub-threads) share a
// session pin, so a recorded cache state can belong to a longer sibling
// thread. A state recorded at more messages than this turn carries says
// nothing about this thread's cache and is priced as unknown.
func TestDecideSwitchIgnoresCacheStateRecordedByALongerSiblingThread(t *testing.T) {
	sibling := routingpolicy.SwitchInput{
		Current: "gpt-6-luna", Fresh: switchTestPrefixCached, EstimatedInputTokens: 40_000, PromptTokens: 800_000,
		CachedPromptTokens: 600_000, Now: switchTestNow, MessageCount: 40,
		ModelCaches: sessionpin.ModelCaches{
			"gpt-6-luna":           {ServedAt: switchTestNow.Add(-10 * time.Second), PromptTokens: 800_000, MessageCount: 600},
			switchTestPrefixCached: {ServedAt: switchTestNow.Add(-time.Minute), PromptTokens: 790_000, MessageCount: 590},
		},
	}
	unknown := sibling
	unknown.PromptTokens = 0
	unknown.ModelCaches = nil

	got := routingpolicy.DecideSwitch(sibling)
	want := routingpolicy.DecideSwitch(unknown)
	assert.Equal(t, want, got)

	view := routingpolicy.FreshCacheView(sibling)
	assert.False(t, view.Known)
	assert.True(t, view.OtherThread)
	assert.Zero(t, view.MessagesSinceServed)
}

func TestDecideSwitchPricesATrimmedTurnAtItsPriorPromptSize(t *testing.T) {
	now := time.Date(2026, 11, 20, 12, 0, 0, 0, time.UTC)
	trimmed := routingpolicy.SwitchInput{
		Current: "gpt-6.1-sol", Fresh: "gpt-6-luna", EstimatedInputTokens: 100_000, PromptTokens: 300_000,
		PrefixBroken: true, Now: now, MessageCount: 250,
		ModelCaches: sessionpin.ModelCaches{"gpt-6.1-sol": {ServedAt: now.Add(-20 * time.Second), PromptTokens: 300_000, MessageCount: 400}},
	}
	atPriorSize := trimmed
	atPriorSize.EstimatedInputTokens = trimmed.PromptTokens

	assert.Equal(t, routingpolicy.DecideSwitch(atPriorSize).Economics, routingpolicy.DecideSwitch(trimmed).Economics)
}

// The first model lists input at under a third of the second's price but bills
// a cache read at half of input, against under a tenth for the second. Priced
// with every prompt token read from cache it is the dearer model; at a share a
// real session reads, the cheaper one.
const (
	switchTestCheapInputDearCacheRead = "qwen/qwen3-coder-next"
	switchTestDearInputCheapCacheRead = "deepseek/deepseek-v4-pro-0813"
)

func TestDecideSwitchPricesTheWarmTurnAtTheSessionsCacheShare(t *testing.T) {
	observed := routingpolicy.SwitchInput{
		Current: switchTestDearInputCheapCacheRead, Fresh: switchTestCheapInputDearCacheRead,
		EstimatedInputTokens: 100_000, PromptTokens: 100_000, CachedPromptTokens: 85_000,
		Now: switchTestNow, UpgradeConfidence: 0.3, UpgradeConfidenceLow: true,
	}
	unobserved := observed
	unobserved.CachedPromptTokens = 0

	fullyRead := routingpolicy.DecideSwitch(unobserved)
	assert.InDelta(t, 1, fullyRead.Economics.WarmCacheShare, 0)
	assert.False(t, fullyRead.Economics.Downgrade)
	assert.Equal(t, routingpolicy.SwitchReasonUpgradeConfidenceLow, fullyRead.Reason)
	assert.Equal(t, switchTestDearInputCheapCacheRead, fullyRead.Serve)
	assert.False(t, fullyRead.Switch)

	atShare := routingpolicy.DecideSwitch(observed)
	assert.InDelta(t, 0.85, atShare.Economics.WarmCacheShare, 1e-9)
	assert.True(t, atShare.Economics.Downgrade)
	assert.Equal(t, routingpolicy.SwitchReasonDowngrade, atShare.Reason)
	assert.Equal(t, switchTestCheapInputDearCacheRead, atShare.Serve)
	assert.True(t, atShare.Switch)
	assert.Less(t, atShare.Economics.HorizonTurns, fullyRead.Economics.HorizonTurns)
	assert.InDelta(t, 0.01352, atShare.Economics.MoveValueUSD/float64(atShare.Economics.HorizonTurns), 1e-5)
	assert.InDelta(t, fullyRead.Economics.EvictionUSD, atShare.Economics.EvictionUSD, 1e-12)

	gated := observed
	gated.DowngradeConfidence, gated.DowngradeConfidenceLow = 0.3, true
	held := routingpolicy.DecideSwitch(gated)
	assert.True(t, held.Economics.Downgrade)
	assert.Equal(t, routingpolicy.SwitchReasonDowngradeConfidenceLow, held.Reason)
	assert.Equal(t, switchTestDearInputCheapCacheRead, held.Serve)
	assert.False(t, held.Switch)
}

func TestDecideSwitchKeepsTheObservedShareOnColdAndBrokenPrefixTurns(t *testing.T) {
	observed := routingpolicy.SwitchInput{
		Current: switchTestDearInputCheapCacheRead, Fresh: switchTestCheapInputDearCacheRead,
		EstimatedInputTokens: 100_000, PromptTokens: 100_000, CachedPromptTokens: 85_000, Now: switchTestNow,
	}
	cold := observed
	cold.CacheCold = true
	broken := observed
	broken.PrefixBroken = true

	assert.InDelta(t, 0.85, routingpolicy.DecideSwitch(cold).Economics.WarmCacheShare, 1e-9)
	assert.InDelta(t, 0.85, routingpolicy.DecideSwitch(broken).Economics.WarmCacheShare, 1e-9)
}

func TestDecideSwitchPricesAnUnusableCacheShareAsAFullyReadPrompt(t *testing.T) {
	fullyRead := routingpolicy.SwitchInput{
		Current: switchTestHigh, Fresh: switchTestMid, EstimatedInputTokens: 80_000, PromptTokens: 80_000,
		CachedPromptTokens: 80_000, Now: switchTestNow,
	}
	cases := []struct {
		name   string
		cached int
		prompt int
	}{
		{"no cached tokens recorded", 0, 80_000},
		{"cached tokens without a prior prompt", 60_000, 0},
		{"more cached tokens than the prior prompt", 120_000, 80_000},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			input := fullyRead
			input.CachedPromptTokens = tc.cached
			input.PromptTokens = tc.prompt
			assert.Equal(t, routingpolicy.DecideSwitch(fullyRead).Economics, routingpolicy.DecideSwitch(input).Economics)
		})
	}
}

func TestDecideSwitchHoldsWarmDowngradeOnShortHorizon(t *testing.T) {
	verdict := routingpolicy.DecideSwitch(routingpolicy.SwitchInput{
		Current:              switchTestMid,
		Fresh:                switchTestLow,
		EstimatedInputTokens: 200_000,
		PromptTokens:         200_000,
		Now:                  switchTestNow,
	})
	assert.Equal(t, switchTestMid, verdict.Serve)
	assert.False(t, verdict.Switch)
	assert.Equal(t, routingpolicy.SwitchReasonDowngradePending, verdict.Reason)
}

func TestDecideSwitchHoldsLowConfidenceDowngrade(t *testing.T) {
	verdict := routingpolicy.DecideSwitch(routingpolicy.SwitchInput{
		Current:                switchTestMid,
		Fresh:                  switchTestLow,
		EstimatedInputTokens:   200_000,
		PromptTokens:           200_000,
		CacheCold:              true,
		DowngradeConfidenceLow: true,
		Now:                    switchTestNow,
	})
	assert.Equal(t, switchTestMid, verdict.Serve)
	assert.False(t, verdict.Switch)
	assert.Equal(t, routingpolicy.SwitchReasonDowngradeConfidenceLow, verdict.Reason)
}
