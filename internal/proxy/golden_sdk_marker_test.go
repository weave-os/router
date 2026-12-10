package proxy_test

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"testing"

	"github.com/stretchr/testify/require"

	"weave-os/router/internal/providers"
	"weave-os/router/internal/requestcontext"
	"weave-os/router/internal/router"
)

func goldenShowReasoningCtx(ctx context.Context) context.Context {
	return context.WithValue(ctx, requestcontext.InstallationShowModelSelectionReasoningContextKey{}, true)
}

func goldenAutoResponsesBody(stream bool) string {
	return fmt.Sprintf(`{"model":"auto","stream":%t,"input":[{"type":"message","role":"user","content":[{"type":"input_text","text":"Say hello"}]}]}`, stream)
}

func goldenAutoAnthropicBody(stream bool) string {
	return fmt.Sprintf(`{"model":"auto","max_tokens":4096,"stream":%t,"messages":[{"role":"user","content":"Say hello"}]}`, stream)
}

func goldenAutoOpenAIChatBody(stream bool) string {
	return fmt.Sprintf(`{"model":"auto","stream":%t,"messages":[{"role":"user","content":"Say hello"}]}`, stream)
}

func TestProgrammaticSDKClientsNeverReceiveRoutingMarker(t *testing.T) {
	t.Parallel()

	openAIJSHeaders := map[string]string{"User-Agent": "OpenAI/JS 6.37.0"}
	anthropicSDKHeaders := map[string]string{"User-Agent": "Anthropic/JS 0.39.0"}
	unknownAppHeaders := map[string]string{"X-App": "custom-voice-agent", "User-Agent": "OpenAI/JS 6.37.0"}

	var scenarios []goldenScenario
	for _, stream := range []bool{true, false} {
		suffix := "_" + streamName(stream)
		scenarios = append(scenarios,
			goldenScenario{
				name:      "responses_openai_js_sdk_translated" + suffix,
				ingress:   ingressResponses,
				decisions: []router.Decision{goldenAnthropicDecision},
				upstreams: map[string][]goldenStep{providers.ProviderAnthropic: {anthropicOK(stream, "hello caller")}},
				requests:  []goldenRequest{{body: goldenAutoResponsesBody(stream), headers: openAIJSHeaders, decorateContext: goldenShowReasoningCtx}},
			},
			goldenScenario{
				name:      "responses_openai_js_sdk_native" + suffix,
				ingress:   ingressResponses,
				decisions: []router.Decision{goldenOpenAIDecision},
				upstreams: map[string][]goldenStep{providers.ProviderOpenAI: {responsesOK(stream, "hello caller")}},
				requests:  []goldenRequest{{body: goldenAutoResponsesBody(stream), headers: openAIJSHeaders, decorateContext: goldenShowReasoningCtx}},
			},
			goldenScenario{
				name:      "responses_unknown_x_app" + suffix,
				ingress:   ingressResponses,
				decisions: []router.Decision{goldenAnthropicDecision},
				upstreams: map[string][]goldenStep{providers.ProviderAnthropic: {anthropicOK(stream, "hello caller")}},
				requests:  []goldenRequest{{body: goldenAutoResponsesBody(stream), headers: unknownAppHeaders, decorateContext: goldenShowReasoningCtx}},
			},
			goldenScenario{
				name:      "openai_chat_js_sdk" + suffix,
				ingress:   ingressOpenAIHTTP,
				decisions: []router.Decision{goldenCompatDecision},
				upstreams: map[string][]goldenStep{providers.ProviderFireworks: {compatOK(stream, "hello caller")}},
				requests:  []goldenRequest{{body: goldenAutoOpenAIChatBody(stream), headers: openAIJSHeaders, decorateContext: goldenShowReasoningCtx}},
			},
			goldenScenario{
				name:      "anthropic_messages_js_sdk" + suffix,
				ingress:   ingressAnthropicHTTP,
				decisions: []router.Decision{goldenAnthropicDecision},
				upstreams: map[string][]goldenStep{providers.ProviderAnthropic: {anthropicOK(stream, "hello caller")}},
				requests:  []goldenRequest{{body: goldenAutoAnthropicBody(stream), headers: anthropicSDKHeaders, decorateContext: goldenShowReasoningCtx}},
			},
		)
	}

	for _, sc := range scenarios {
		t.Run(sc.name, func(t *testing.T) {
			t.Parallel()
			h := newGoldenHarness(t, sc)
			trace := h.serve(t, sc.ingress, sc.requests[0])
			require.Equal(t, http.StatusOK, trace.Response.Status, "response: %+v", trace.Response.Body)
			encoded, err := json.Marshal(trace.Response)
			require.NoError(t, err)
			require.Contains(t, string(encoded), "hello caller")
			require.NotContains(t, string(encoded), "Weave Router")
			require.NotContains(t, string(encoded), "✦")
		})
	}
}

func TestInteractiveHarnessesReceiveRoutingMarker(t *testing.T) {
	t.Parallel()

	claudeCodeHeaders := map[string]string{"User-Agent": "claude-cli/2.1.0 (external, cli)"}
	opencodeHeaders := map[string]string{"X-App": "opencode"}

	scenarios := []goldenScenario{
		{
			name:      "codex_responses_stream_native",
			ingress:   ingressResponses,
			decisions: []router.Decision{goldenOpenAIDecision},
			upstreams: map[string][]goldenStep{providers.ProviderOpenAI: {responsesOK(true, "hello harness")}},
			requests:  []goldenRequest{{body: goldenAutoResponsesBody(true), headers: goldenCodexHeaders, decorateContext: goldenShowReasoningCtx}},
		},
		{
			name:      "codex_responses_stream_translated",
			ingress:   ingressResponses,
			decisions: []router.Decision{goldenAnthropicDecision},
			upstreams: map[string][]goldenStep{providers.ProviderAnthropic: {anthropicOK(true, "hello harness")}},
			requests:  []goldenRequest{{body: goldenAutoResponsesBody(true), headers: goldenCodexHeaders, decorateContext: goldenShowReasoningCtx}},
		},
		{
			name:      "opencode_responses_stream",
			ingress:   ingressResponses,
			decisions: []router.Decision{goldenAnthropicDecision},
			upstreams: map[string][]goldenStep{providers.ProviderAnthropic: {anthropicOK(true, "hello harness")}},
			requests:  []goldenRequest{{body: goldenAutoResponsesBody(true), headers: opencodeHeaders, decorateContext: goldenShowReasoningCtx}},
		},
		{
			name:      "claude_code_messages_stream",
			ingress:   ingressAnthropicHTTP,
			decisions: []router.Decision{goldenAnthropicDecision},
			upstreams: map[string][]goldenStep{providers.ProviderAnthropic: {anthropicOK(true, "hello harness")}},
			requests:  []goldenRequest{{body: goldenAutoAnthropicBody(true), headers: claudeCodeHeaders, decorateContext: goldenShowReasoningCtx}},
		},
	}

	for _, sc := range scenarios {
		t.Run(sc.name, func(t *testing.T) {
			t.Parallel()
			h := newGoldenHarness(t, sc)
			trace := h.serve(t, sc.ingress, sc.requests[0])
			require.Equal(t, http.StatusOK, trace.Response.Status, "response: %+v", trace.Response.Body)
			encoded, err := json.Marshal(trace.Response)
			require.NoError(t, err)
			require.Contains(t, string(encoded), "hello harness")
			require.Contains(t, string(encoded), "Weave Router")
		})
	}
}
