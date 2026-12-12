package routingpolicy

import (
	"bytes"
	"context"
	"log/slog"
	"testing"
	"time"

	"weave-os/router/internal/observability"
	"weave-os/router/internal/providers"
	"weave-os/router/internal/router"
	"weave-os/router/internal/router/continuity"
	"weave-os/router/internal/router/sessionpin"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// Reads a line the live shadow wrote, so renaming a logged field breaks this test
// before it silently empties a replay.
func TestParseSwitchShadowReadsTheLineTheShadowWrites(t *testing.T) {
	now := time.Date(2026, 11, 20, 12, 0, 0, 0, time.UTC)
	installation := uuid.MustParse("00000000-0000-4000-8000-000000000042")
	var logs bytes.Buffer
	log := slog.New(slog.NewJSONHandler(&logs, nil)).With("session_key", "synthetic", "request_id", "r1")
	stayPin := sessionpin.Pin{
		Model: "claude-opus-5-5", Provider: providers.ProviderAnthropic, LastServedModel: "claude-opus-5-5",
		LastTurnEndedAt: now.Add(-2 * time.Hour), LastInputTokens: 1_000, LastCachedReadTokens: 99_000,
	}
	logSwitchShadow(observability.WithLogger(context.Background(), log), switchShadowTurn{
		StayPin: stayPin, Now: now,
		Gate:   continuity.CostGateInput{Fresh: router.Decision{Model: "claude-sonnet-5-5"}, EstimatedInputTokens: 101_000, PrefixBroken: true},
		Served: continuity.CostGateServe{UpgradeConfidence: 0.4, UpgradeConfidenceLow: true},
	}, TurnRoute{
		InstallationID: installation,
		Decision:       router.Decision{Model: "claude-sonnet-5-5:high"},
		PinRole:        "default",
		cacheShape:     TurnCacheShape{MessageCount: 42, UserPrompt: true, SideRequest: true, CacheWriteTTL: time.Hour},
	})

	record, isShadow, err := ParseSwitchShadow(logs.Bytes())
	require.NoError(t, err)
	require.True(t, isShadow)
	assert.Equal(t, "synthetic", record.SessionKey)
	assert.Equal(t, "r1", record.RequestID)
	assert.Equal(t, "default", record.Role)
	assert.Equal(t, installation.String(), record.InstallationID)
	turn := record.Turn()
	assert.Equal(t, record.Time, turn.Input.Now)
	turn.Input.Now = now
	assert.Equal(t, SwitchReplayTurn{Selected: "claude-sonnet-5-5", Input: SwitchInput{
		Current: "claude-opus-5-5", Fresh: "claude-sonnet-5-5", Now: now,
		EstimatedInputTokens: 101_000, PromptTokens: 100_000, MessageCount: 42,
		CacheCold: true, PrefixBroken: true, SideRequest: true, UserPrompt: true,
		CacheWriteTTL: time.Hour, UpgradeConfidence: 0.4, UpgradeConfidenceLow: true,
	}}, turn)
}

func TestParseSwitchShadowAcceptsLogExportsAndRejectsIncompleteLines(t *testing.T) {
	const fields = `"session_key":"s","fresh_model":"a","served_model":"b"`
	cases := []struct {
		name     string
		line     string
		isShadow bool
		err      error
	}{
		{"production handler", `{"time":"2026-01-01T00:00:00Z","message":"router.switch_shadow",` + fields + `}`, true, nil},
		{"log export wrapper", `{"timestamp":"2026-01-01T00:00:00Z","jsonPayload":{"message":"router.switch_shadow",` + fields + `}}`, true, nil},
		{"another event", `{"time":"2026-01-01T00:00:00Z","message":"router.call",` + fields + `}`, false, nil},
		{"another event with a structured message", `{"message":{"text":"router.switch_shadow"}}`, false, nil},
		{"json that is not an object", `["router.switch_shadow"]`, false, nil},
		{"truncated shadow line", `{"time":"2026-01-01T00:00:00Z","message":"router.switch_shadow","session_k`, true, ErrSwitchShadowCorrupt},
		{"truncated line from another event", `{"time":"2026-01-01T00:00:00Z","message":"router.ca`, false, nil},
		{"plain text", `listening on :8080`, false, nil},
		{"no time", `{"message":"router.switch_shadow",` + fields + `}`, true, ErrSwitchShadowIncomplete},
		{"no session", `{"time":"2026-01-01T00:00:00Z","message":"router.switch_shadow","fresh_model":"a","served_model":"b"}`, true, ErrSwitchShadowIncomplete},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			record, isShadow, err := ParseSwitchShadow([]byte(tc.line))
			require.ErrorIs(t, err, tc.err)
			assert.Equal(t, tc.isShadow, isShadow)
			if tc.isShadow && tc.err == nil {
				assert.Equal(t, "2026-01-01T00:00:00Z", record.Time.Format(time.RFC3339))
			}
		})
	}
}

func TestParseSwitchShadowReportsAShadowLineItCannotDecode(t *testing.T) {
	_, isShadow, err := ParseSwitchShadow([]byte(`{"message":"router.switch_shadow","prompt_tokens":"many"}`))
	assert.True(t, isShadow)
	assert.ErrorContains(t, err, "prompt_tokens")
}
