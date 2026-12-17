package main

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

const syntheticLog = "testdata/synthetic.jsonl"

func runReport(t *testing.T, args ...string) report {
	t.Helper()
	var stdout bytes.Buffer
	require.NoError(t, run(args, &stdout, io.Discard))
	var output report
	require.NoError(t, json.Unmarshal(stdout.Bytes(), &output))
	return output
}

func writeLog(t *testing.T, lines ...string) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "log.jsonl")
	require.NoError(t, os.WriteFile(path, []byte(strings.Join(lines, "\n")), 0o600))
	return path
}

func shadowLine(session, request string, second, messages int, model string) string {
	return fmt.Sprintf(`{"time":"2026-01-01T00:00:%02dZ","message":"router.switch_shadow","session_key":%q,"request_id":%q,"fresh_model":%q,"served_model":%q,"estimated_input_tokens":50000,"message_count":%d}`,
		second, session, request, model, model, messages)
}

func TestReportAccountsForEveryLoggedLine(t *testing.T) {
	payload, err := os.ReadFile(syntheticLog)
	require.NoError(t, err)
	output := runReport(t, "-input", syntheticLog)

	assert.Equal(t, excluded{InterleavedSessions: 1, Turns: 2, SideRequests: 1, DuplicateRequests: 1, OtherLines: 1}, output.Excluded)
	assert.Equal(t, 4, output.Sessions)
	assert.Equal(t, bytes.Count(payload, []byte("\n")), output.Turns+output.Excluded.Turns+3)
	assert.NotEmpty(t, output.Limitations)
}

func TestEveryRuleIsMeasuredAgainstItsOwnBenchmark(t *testing.T) {
	output := runReport(t, "-input", syntheticLog, "-downgrade-horizons", "1, 10,200", "-upgrade-horizon", "30")

	names := make([]string, len(output.Rules))
	for i, rule := range output.Rules {
		names[i] = rule.Rule
		assert.Positive(t, rule.BenchmarkUSD, rule.Rule)
		assert.GreaterOrEqual(t, rule.RegretUSD, 0.0, rule.Rule)
		assert.InDelta(t, rule.CostUSD-rule.BenchmarkUSD, rule.RegretUSD, 1e-9, rule.Rule)
		assert.Zero(t, rule.LowerBoundOnlySessions, rule.Rule)
	}
	assert.Equal(t, []string{"cost_gate_selection", "follow_pick", "horizon_1_30", "horizon_10_30", "horizon_200_30"}, names)
	assert.Zero(t, output.Rules[1].BelowPickTurns, "following every pick never serves below it")
}

func TestLogOrderDoesNotChangeTheReport(t *testing.T) {
	payload, err := os.ReadFile(syntheticLog)
	require.NoError(t, err)
	lines := strings.Split(strings.TrimSpace(string(payload)), "\n")
	slices.Reverse(lines)

	inOrder, reversed := runReport(t, "-input", syntheticLog), runReport(t, "-input", writeLog(t, lines...))
	assert.Equal(t, inOrder.Excluded, reversed.Excluded)
	assert.Equal(t, inOrder.Sessions, reversed.Sessions)
	assert.Equal(t, inOrder.Turns, reversed.Turns)
	require.Len(t, reversed.Rules, len(inOrder.Rules))
	for i := range inOrder.Rules {
		assert.InDelta(t, inOrder.Rules[i].CostUSD, reversed.Rules[i].CostUSD, 1e-9)
		assert.InDelta(t, inOrder.Rules[i].BenchmarkUSD, reversed.Rules[i].BenchmarkUSD, 1e-9)
		assert.Equal(t, inOrder.Rules[i].Switches, reversed.Rules[i].Switches)
		assert.Equal(t, inOrder.Rules[i].BelowPickTurns, reversed.Rules[i].BelowPickTurns)
	}
}

// An escalation that rolls back routes the request a second time, so the request
// logs two lines and only the later one is the final selection.
func TestARequestRoutedTwiceKeepsTheFinalSelection(t *testing.T) {
	first := shadowLine("s", "r1", 1, 1, "claude-sonnet-5-5")
	abandoned := shadowLine("s", "r2", 2, 3, "claude-opus-5-5")
	final := shadowLine("s", "r2", 3, 3, "claude-sonnet-5-5")
	last := shadowLine("s", "r3", 4, 5, "claude-sonnet-5-5")
	want := runReport(t, "-input", writeLog(t, first, final, last))

	for _, lines := range [][]string{{first, abandoned, final, last}, {last, final, abandoned, first}} {
		output := runReport(t, "-input", writeLog(t, lines...))
		assert.Equal(t, want.Rules, output.Rules)
		assert.Equal(t, 3, output.Turns)
		assert.Equal(t, 1, output.Excluded.DuplicateRequests)
	}
}

func TestSessionsAreKeptApartByInstallationAndRole(t *testing.T) {
	first := shadowLine("shared", "r1", 1, 9, "claude-sonnet-5-5")
	second := strings.Replace(shadowLine("shared", "r2", 2, 3, "claude-sonnet-5-5"), `"session_key"`, `"role":"other","session_key"`, 1)
	third := strings.Replace(shadowLine("shared", "r3", 3, 1, "claude-sonnet-5-5"), `"session_key"`, `"installation_id":"other","session_key"`, 1)

	output := runReport(t, "-input", writeLog(t, first, second, third))
	assert.Equal(t, 3, output.Sessions)
	assert.Zero(t, output.Excluded.InterleavedSessions)
}

// Reports get pasted into issues, so a session is located by its line in the input
// and the identifiers that line carries stay out of the output.
func TestTheWorstSessionIsNamedByItsLineAndNotItsKey(t *testing.T) {
	path := writeLog(t, "boot",
		shadowLine("private-key", "private-request", 1, 1, "claude-opus-5-5"),
		shadowLine("private-key", "r2", 2, 3, "claude-sonnet-5-5"),
	)
	var stdout bytes.Buffer
	require.NoError(t, run([]string{"-input", path}, &stdout, io.Discard))
	assert.NotContains(t, stdout.String(), "private-")

	var output report
	require.NoError(t, json.Unmarshal(stdout.Bytes(), &output))
	require.NotNil(t, output.Rules[0].WorstSession)
	assert.Equal(t, 2, output.Rules[0].WorstSession.FirstLine)
}

func TestHelpIsNotAFailure(t *testing.T) {
	var usage bytes.Buffer
	require.NoError(t, run([]string{"-h"}, io.Discard, &usage))
	assert.Contains(t, usage.String(), "-downgrade-horizons")
}

func TestARequestIDSharedByTwoSessionsKeepsBoth(t *testing.T) {
	output := runReport(t, "-input", writeLog(t,
		shadowLine("a", "r1", 1, 1, "claude-sonnet-5-5"),
		shadowLine("b", "r1", 2, 1, "claude-opus-5-5"),
	))
	assert.Equal(t, 2, output.Sessions)
	assert.Zero(t, output.Excluded.DuplicateRequests)
}

func TestUnratedModelsAreExcludedAndCounted(t *testing.T) {
	output := runReport(t, "-input", writeLog(t,
		shadowLine("priced", "r1", 1, 1, "claude-sonnet-5-5"),
		shadowLine("unpriced", "r2", 1, 1, "synthetic-unpriced-model"),
	))
	assert.Equal(t, 1, output.Sessions)
	assert.Equal(t, 1, output.Excluded.UnratedSessions)
}

func TestRunRejectsUnusableInput(t *testing.T) {
	incomplete := strings.Replace(shadowLine("s", "r", 1, 1, "claude-sonnet-5-5"), `"session_key":"s",`, "", 1)
	cases := []struct {
		name string
		args []string
		want string
	}{
		{"no input", nil, "-input PATH"},
		{"missing file", []string{"-input", filepath.Join(t.TempDir(), "absent")}, "open switch shadow log"},
		{"zero horizon", []string{"-input", syntheticLog, "-downgrade-horizons", "10,0"}, `"0" must be a positive`},
		{"zero upgrade horizon", []string{"-input", syntheticLog, "-upgrade-horizon", "0"}, "upgrade horizon"},
		{"incomplete shadow line", []string{"-input", writeLog(t, "boot", incomplete)}, "line 2:"},
		{"no shadow lines", []string{"-input", writeLog(t, "boot")}, "no router.switch_shadow session"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			assert.ErrorContains(t, run(tc.args, io.Discard, io.Discard), tc.want)
		})
	}
}
