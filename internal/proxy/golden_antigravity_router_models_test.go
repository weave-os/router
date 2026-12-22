package proxy_test

import (
	"context"

	"weave-os/router/internal/auth"
	"weave-os/router/internal/providers"
	"weave-os/router/internal/router"
)

const (
	goldenAntigravityGPTModel    = "gpt-6.2-sol"
	goldenAntigravityClaudeModel = "claude-opus-5-5"
)

const goldenAntigravityReasoningToolBody = `{"contents":[{"role":"user","parts":[{"text":"plan the fix"}]}],` +
	`"generationConfig":{"thinkingConfig":{"thinkingLevel":"HIGH"}},` +
	`"tools":[{"functionDeclarations":[{"name":"update_steps","parameters":{"type":"OBJECT","properties":{"steps":{"type":"ARRAY","maxItems":"12","items":{"type":"STRING"}}}}}]}]}`

var goldenAntigravityHeaders = map[string]string{"X-App": "antigravity"}

// goldenAntigravityScenarios pins the Antigravity App's Router-listed models:
// a picked Claude model is served as-is over the router's own choice on the caller's own plan even when it
// looks spent, and a GPT reasoning turn with tools
// goes to OpenAI's Responses endpoint, which serves function tools with
// reasoning effort.
func goldenAntigravityScenarios() []goldenScenario {
	pickedOnSpentPlan := func(ctx context.Context) context.Context {
		return auth.WithClientModelPassthrough(goldenSubscriptionCtx(ctx))
	}
	return []goldenScenario{
		{name: ingressGemini + "_stream_antigravity_picked_claude_model_stays_on_own_plan", ingress: ingressGemini,
			configure: exhaustSubscription, credentials: map[string]string{goldenSubscription: goldenCredentialLabels[goldenSubscription]},
			decisions: []router.Decision{goldenAnthropicDecision},
			upstreams: map[string][]goldenStep{providers.ProviderAnthropic: {goldenOK("text/event-stream", goldenAnthropicStream(goldenAntigravityClaudeModel, "picked claude"))}},
			requests: []goldenRequest{{body: goldenGeminiHistoryBody, path: "/v1beta/models/" + goldenAntigravityClaudeModel + ":streamGenerateContent",
				headers: goldenAntigravityHeaders, decorateContext: pickedOnSpentPlan}}},
		{name: ingressGemini + "_stream_antigravity_gpt_reasoning_tool_turn_uses_responses", ingress: ingressGemini,
			decisions: []router.Decision{decision(providers.ProviderOpenAI, goldenAntigravityGPTModel)},
			upstreams: map[string][]goldenStep{providers.ProviderOpenAI: {goldenOK("text/event-stream", goldenResponsesStream(goldenAntigravityGPTModel, "planned"))}},
			requests:  []goldenRequest{{body: goldenAntigravityReasoningToolBody, path: goldenGeminiPath(true), headers: goldenAntigravityHeaders}}},
	}
}
