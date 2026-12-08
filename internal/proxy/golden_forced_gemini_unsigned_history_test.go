package proxy_test

import (
	"fmt"
	"net/http"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"weave-os/router/internal/providers"
	"weave-os/router/internal/requestcontext"
	"weave-os/router/internal/router"
)

const goldenSignedHistoryGeminiModel = "gemini-4-neon"

// goldenGeminiPlaceholderSignature is Google's documented placeholder for a
// function call that no Gemini model signed.
const goldenGeminiPlaceholderSignature = "skip_thought_signature_validator"

func forcedGeminiUnsignedHistoryScenario(name, ingress string, requests ...goldenRequest) goldenScenario {
	return goldenScenario{
		name: ingress + "_" + name, ingress: ingress,
		decisions: []router.Decision{decision(providers.ProviderAnthropic, goldenAnthropicModel)},
		upstreams: map[string][]goldenStep{
			providers.ProviderGoogle:    {geminiOK(false, "served on the forced gemini model"), geminiOK(true, "served on the forced gemini model")},
			providers.ProviderAnthropic: anthropicSteps(len(requests)),
			providers.ProviderOpenAI:    {goldenResponsesOK("served on openai")},
		},
		requests: requests,
	}
}

func requireServedOnGeminiWithPlaceholder(t *testing.T, served goldenRequestTrace) {
	t.Helper()
	require.Equal(t, http.StatusOK, served.Response.Status, "response: %+v", served.Response.Body)
	require.NotEmpty(t, served.Attempts)
	last := served.Attempts[len(served.Attempts)-1]
	require.Equal(t, providers.ProviderGoogle, last.Provider, "attempts: %+v", served.Attempts)
	require.Equal(t, goldenSignedHistoryGeminiModel, last.Model, "forced model: %+v", served.Attempts)
	require.Equal(t, "ok", last.Outcome)
	require.Contains(t, fmt.Sprint(last.Body), goldenGeminiPlaceholderSignature)
}

// TestForcedGeminiModelServesUnsignedToolHistory states the invariant: a user
// who forces a Gemini model that requires signed tool history keeps that model
// even when earlier tool calls came from another model and carry no Gemini
// thought signature. Those calls reach Google with the placeholder signature
// instead of the force being dropped for the turn.
func TestForcedGeminiModelServesUnsignedToolHistory(t *testing.T) {
	t.Parallel()
	first := conversationUser("list the files")
	toolUse := conversationToolUse("toolu_claude_1", "Bash", `{"command":"ls"}`)
	toolResult := conversationToolResult("toolu_claude_1", "main.go")
	force := conversationUser("/force-model " + goldenSignedHistoryGeminiModel)
	codexHeaders := goldenCodexSessionHeadersFor("e1a1")
	codexHeaders[requestcontext.ForceModelHeader] = goldenSignedHistoryGeminiModel
	for _, sc := range []goldenScenario{
		forcedGeminiUnsignedHistoryScenario("force_model_command_serves_unsigned_claude_tool_history_on_gemini", ingressAnthropic,
			conversationCmd(first, toolUse, toolResult, force),
			goldenRequest{body: conversationBody(false, first, toolUse, toolResult, force, conversationAssistant("forced"), conversationUser("continue")), advance: time.Second}),
		forcedGeminiUnsignedHistoryScenario("force_header_serves_unsigned_codex_tool_history_on_gemini", ingressResponses,
			goldenRequest{body: goldenCodexToolTurnPrefix + `]}`, headers: codexHeaders, decorateContext: goldenCodexCtx}),
	} {
		t.Run(sc.name, func(t *testing.T) {
			t.Parallel()
			h := newGoldenHarness(t, sc)
			var served goldenRequestTrace
			for _, req := range sc.requests {
				served = h.serve(t, sc.ingress, req)
			}
			requireServedOnGeminiWithPlaceholder(t, served)
		})
	}
}
