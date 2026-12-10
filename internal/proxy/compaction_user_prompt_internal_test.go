package proxy

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"testing"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"weave-os/router/internal/dispatch"
	"weave-os/router/internal/flags"
	"weave-os/router/internal/providers"
	"weave-os/router/internal/requestcontext"
	"weave-os/router/internal/router"
	"weave-os/router/internal/translate"
)

type turnTrimOutcome struct {
	prefixTrimmed bool
	prefixBroken  bool
}

func newTurnLoopTrimTestService(provider, model string) *Service {
	scorer := &authoritativeTestRouter{decision: router.Decision{
		Provider: provider,
		Model:    model,
		Reason:   "cluster:v0.2",
	}}
	clients := map[string]providers.Client{
		providers.ProviderAnthropic: &stripFailureProvider{},
		providers.ProviderGoogle:    &stripFailureProvider{},
	}
	return withHMMPorts(NewService(scorer, dispatch.NewClients(clients), nil, &rolePinStore{}, false, provider, model, nil))
}

func runTurnForTrimTest(t *testing.T, svc *Service, ctx context.Context, installationID uuid.UUID, sessionID string, envelope *translate.RequestEnvelope) turnTrimOutcome {
	t.Helper()
	if sessionID != "" {
		ctx = requestcontext.WithClientIdentity(ctx, requestcontext.ClientIdentity{SessionID: sessionID})
	}
	features := envelope.RoutingFeatures()
	turnResult, err := svc.runTurnLoop(
		ctx,
		envelope,
		features,
		testTurnRequest(ctx, "test-api-key", installationID),
		"",
		http.Header{},
		router.Request{
			RequestedModel:       features.Model,
			EstimatedInputTokens: features.Tokens,
			ConversationMessages: conversationMessagesForRouting(envelope),
		},
	)
	require.NoError(t, err)
	return turnTrimOutcome{
		prefixTrimmed: turnResult.PrefixTrimmed,
		prefixBroken:  turnResult.PrefixBroken,
	}
}

func buildAnthropicToolHistoryMessages(toolRoundTrips int) []map[string]any {
	messages := []map[string]any{
		{"role": "user", "content": "inspect the package"},
	}
	for roundTrip := 1; roundTrip <= toolRoundTrips; roundTrip++ {
		callID := fmt.Sprintf("toolu_round_%d", roundTrip)
		messages = append(messages,
			map[string]any{
				"role": "assistant",
				"content": []map[string]any{{
					"type":  "tool_use",
					"id":    callID,
					"name":  "Read",
					"input": map[string]any{"path": fmt.Sprintf("file_%d.go", roundTrip)},
				}},
			},
			map[string]any{
				"role": "user",
				"content": []map[string]any{{
					"type":        "tool_result",
					"tool_use_id": callID,
					"content":     "ok",
				}},
			},
		)
	}
	return messages
}

func buildOpenAIToolHistoryMessages(toolRoundTrips int) []map[string]any {
	messages := []map[string]any{
		{"role": "user", "content": "inspect the package"},
	}
	for roundTrip := 1; roundTrip <= toolRoundTrips; roundTrip++ {
		callID := fmt.Sprintf("call_round_%d", roundTrip)
		messages = append(messages,
			map[string]any{
				"role": "assistant",
				"tool_calls": []map[string]any{{
					"id":   callID,
					"type": "function",
					"function": map[string]any{
						"name":      "Read",
						"arguments": fmt.Sprintf(`{"path":"file_%d.go"}`, roundTrip),
					},
				}},
			},
			map[string]any{
				"role":         "tool",
				"tool_call_id": callID,
				"content":      "ok",
			},
		)
	}
	return messages
}

func buildGeminiToolHistoryContents(toolRoundTrips int) []map[string]any {
	contents := []map[string]any{
		{"role": "user", "parts": []map[string]any{{"text": "inspect the package"}}},
	}
	for roundTrip := 1; roundTrip <= toolRoundTrips; roundTrip++ {
		contents = append(contents,
			map[string]any{
				"role": "model",
				"parts": []map[string]any{{
					"functionCall": map[string]any{
						"name": "Read",
						"args": map[string]any{"path": fmt.Sprintf("file_%d.go", roundTrip)},
					},
				}},
			},
			map[string]any{
				"role": "user",
				"parts": []map[string]any{{
					"functionResponse": map[string]any{
						"name":     "Read",
						"response": map[string]any{"ok": true},
					},
				}},
			},
		)
	}
	return contents
}

func parseAnthropicBody(t *testing.T, messages []map[string]any) *translate.RequestEnvelope {
	t.Helper()
	payload, err := json.Marshal(map[string]any{
		"model":      "claude-sonnet-5",
		"max_tokens": 1024,
		"messages":   messages,
	})
	require.NoError(t, err)
	envelope, err := translate.ParseAnthropic(payload)
	require.NoError(t, err)
	return envelope
}

func parseOpenAIBody(t *testing.T, messages []map[string]any) *translate.RequestEnvelope {
	t.Helper()
	payload, err := json.Marshal(map[string]any{
		"model":    "gpt-5.5",
		"messages": messages,
	})
	require.NoError(t, err)
	envelope, err := translate.ParseOpenAI(payload)
	require.NoError(t, err)
	return envelope
}

func parseGeminiBody(t *testing.T, contents []map[string]any) *translate.RequestEnvelope {
	t.Helper()
	payload, err := json.Marshal(map[string]any{
		"model":    "gemini-3-pro-preview",
		"contents": contents,
	})
	require.NoError(t, err)
	envelope, err := translate.ParseGemini(payload)
	require.NoError(t, err)
	return envelope
}

func TestTurnLoop_UserPromptAfterToolCallsDoesNotTriggerPrefixTrim(t *testing.T) {
	svc := newTurnLoopTrimTestService(providers.ProviderAnthropic, "claude-sonnet-5")
	ctx := flags.WithOverrides(context.Background(), flags.Overrides{
		Bools: map[flags.Key]bool{
			flags.KeyPrefixTrimFreeSwitch: true,
		},
	})
	installationID := uuid.New()
	sessionID := "session-anthropic-trim"

	// Turn 1: initial user prompt + 4 tool round-trips (9 messages, 4 tool calls).
	turn1Messages := buildAnthropicToolHistoryMessages(4)
	outcome := runTurnForTrimTest(t, svc, ctx, installationID, sessionID, parseAnthropicBody(t, turn1Messages))
	assert.False(t, outcome.prefixTrimmed, "initial turn must not report a prefix trim")
	assert.False(t, outcome.prefixBroken, "initial turn must not break prefix")

	// Turn 2: strictly extended transcript with assistant text + a typed user prompt (11 messages).
	turn2Messages := append(
		append([]map[string]any(nil), turn1Messages...),
		map[string]any{"role": "assistant", "content": "Finished inspecting the package."},
		map[string]any{"role": "user", "content": "now add unit tests"},
	)
	outcome = runTurnForTrimTest(t, svc, ctx, installationID, sessionID, parseAnthropicBody(t, turn2Messages))
	assert.False(t, outcome.prefixTrimmed, "typing a user prompt after tool calls must not trigger a false prefix trim")
	assert.False(t, outcome.prefixBroken, "typing a user prompt after tool calls must not mark the prefix broken")

	// Turn 3: real trim after the user prompt drops one earlier tool round-trip (-2 messages, -1 call)
	// while appending two text exchanges (+4 messages), growing message count 11 -> 13 while calls drop 4 -> 3.
	turn3Messages := append([]map[string]any{turn2Messages[0]}, turn2Messages[3:]...)
	turn3Messages = append(
		turn3Messages,
		map[string]any{"role": "assistant", "content": "Added unit tests."},
		map[string]any{"role": "user", "content": "run them"},
		map[string]any{"role": "assistant", "content": "All tests pass."},
		map[string]any{"role": "user", "content": "summarize the diff"},
	)
	require.Greater(t, len(turn3Messages), len(turn2Messages))
	outcome = runTurnForTrimTest(t, svc, ctx, installationID, sessionID, parseAnthropicBody(t, turn3Messages))
	assert.True(t, outcome.prefixTrimmed, "dropping an earlier tool call must still detect history trimming even when message count grows")
	assert.True(t, outcome.prefixBroken, "genuine trim with free switch enabled must mark the prefix broken")

	// Turn 4: mid-history compaction collapses message count after a typed user prompt.
	turn4Messages := []map[string]any{
		turn1Messages[0],
		{"role": "assistant", "content": "Compacted summary of prior work."},
		{"role": "user", "content": "continue"},
	}
	outcome = runTurnForTrimTest(t, svc, ctx, installationID, sessionID, parseAnthropicBody(t, turn4Messages))
	assert.True(t, outcome.prefixTrimmed, "message-count collapse must still be detected as compaction")
	assert.True(t, outcome.prefixBroken, "message-count collapse must mark the prefix broken")
}

func TestTurnLoop_PrefixBrokenStaysFalseWhenFreeSwitchDisabled(t *testing.T) {
	svc := newTurnLoopTrimTestService(providers.ProviderAnthropic, "claude-sonnet-5")
	ctx := flags.WithOverrides(context.Background(), flags.Overrides{
		Bools: map[flags.Key]bool{
			flags.KeyPrefixTrimFreeSwitch: false,
		},
	})
	installationID := uuid.New()
	sessionID := "session-free-switch-disabled"

	turn1Messages := buildAnthropicToolHistoryMessages(4)
	_ = runTurnForTrimTest(t, svc, ctx, installationID, sessionID, parseAnthropicBody(t, turn1Messages))

	compactedMessages := []map[string]any{
		turn1Messages[0],
		{"role": "assistant", "content": "compacted summary"},
		{"role": "user", "content": "next"},
	}
	outcome := runTurnForTrimTest(t, svc, ctx, installationID, sessionID, parseAnthropicBody(t, compactedMessages))
	assert.True(t, outcome.prefixTrimmed)
	assert.False(t, outcome.prefixBroken, "free switch disabled must keep PrefixBroken false")
}

func TestTurnLoop_OpenAIAndGeminiUserPromptAfterToolCalls(t *testing.T) {
	ctx := flags.WithOverrides(context.Background(), flags.Overrides{
		Bools: map[flags.Key]bool{
			flags.KeyPrefixTrimFreeSwitch: true,
		},
	})

	t.Run("openai", func(t *testing.T) {
		svc := newTurnLoopTrimTestService(providers.ProviderAnthropic, "claude-sonnet-5")
		installationID := uuid.New()
		sessionID := "session-openai-trim"

		turn1Messages := buildOpenAIToolHistoryMessages(4)
		outcome := runTurnForTrimTest(t, svc, ctx, installationID, sessionID, parseOpenAIBody(t, turn1Messages))
		assert.False(t, outcome.prefixTrimmed)

		turn2Messages := append(
			append([]map[string]any(nil), turn1Messages...),
			map[string]any{"role": "assistant", "content": "Finished inspecting."},
			map[string]any{"role": "user", "content": "now add tests"},
		)
		outcome = runTurnForTrimTest(t, svc, ctx, installationID, sessionID, parseOpenAIBody(t, turn2Messages))
		assert.False(t, outcome.prefixTrimmed, "OpenAI user prompt after tool calls must not trigger a false prefix trim")
		assert.False(t, outcome.prefixBroken)
	})

	t.Run("gemini", func(t *testing.T) {
		svc := newTurnLoopTrimTestService(providers.ProviderGoogle, "gemini-3-pro-preview")
		installationID := uuid.New()
		sessionID := "session-gemini-trim"

		turn1Contents := buildGeminiToolHistoryContents(4)
		outcome := runTurnForTrimTest(t, svc, ctx, installationID, sessionID, parseGeminiBody(t, turn1Contents))
		assert.False(t, outcome.prefixTrimmed)

		turn2Contents := append(
			append([]map[string]any(nil), turn1Contents...),
			map[string]any{"role": "model", "parts": []map[string]any{{"text": "Finished inspecting."}}},
			map[string]any{"role": "user", "parts": []map[string]any{{"text": "now add tests"}}},
		)
		outcome = runTurnForTrimTest(t, svc, ctx, installationID, sessionID, parseGeminiBody(t, turn2Contents))
		assert.False(t, outcome.prefixTrimmed, "Gemini user prompt after tool calls must not trigger a false prefix trim")

		turn3Contents := append([]map[string]any{turn2Contents[0]}, turn2Contents[3:]...)
		turn3Contents = append(
			turn3Contents,
			map[string]any{"role": "model", "parts": []map[string]any{{"text": "Added tests."}}},
			map[string]any{"role": "user", "parts": []map[string]any{{"text": "run them"}}},
		)
		outcome = runTurnForTrimTest(t, svc, ctx, installationID, sessionID, parseGeminiBody(t, turn3Contents))
		assert.True(t, outcome.prefixTrimmed, "Gemini rolling-window trim dropping a historical functionCall must be detected")
		assert.True(t, outcome.prefixBroken)
	})
}
