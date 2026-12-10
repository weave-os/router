package proxy_test

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"weave-os/router/internal/providers"
	"weave-os/router/internal/router"
)

const goldenAutoOnlyToolModel = "claude-sonnet-5-5"

const goldenForcedToolAnthropicBody = `{"model":"claude-sonnet-5-5","max_tokens":1200,` +
	`"tools":[{"name":"ping","description":"Check that the service is up.","input_schema":{"type":"object","properties":{}}}],` +
	`"tool_choice":{"type":"tool","name":"ping"},"messages":[{"role":"user","content":"Say hello."}]}`

const goldenForcedToolOpenAIStreamBody = `{"model":"gpt-5","stream":true,` +
	`"tools":[{"type":"function","function":{"name":"ping","parameters":{"type":"object","properties":{}}}}],` +
	`"tool_choice":"required","messages":[{"role":"user","content":"Say hello."}]}`

// The streaming scenarios send a harness client so the routing notice is
// emitted; only interactive coding harnesses get it.
var goldenOpencodeHarnessHeaders = map[string]string{"X-App": "opencode"}

const goldenForcedToolResponsesStreamBody = `{"model":"gpt-5","stream":true,` +
	`"tools":[{"type":"function","name":"ping","parameters":{"type":"object","properties":{}}}],` +
	`"tool_choice":"required","input":[{"type":"message","role":"user","content":[{"type":"input_text","text":"Say hello."}]}]}`

const goldenForcedToolOpenAIBody = `{"model":"gpt-5",` +
	`"tools":[{"type":"function","function":{"name":"ping","parameters":{"type":"object","properties":{}}}}],` +
	`"tool_choice":"required","messages":[{"role":"user","content":"Say hello."}]}`

// goldenToolChoiceDowngradeScenarios pin the response header that reports a
// forced tool_choice rewritten to auto for a model that rejects forced choices:
// set before an eager streaming Chat notice commits the response, cleared by a
// failover attempt that keeps the forced choice while headers are still open,
// kept (like x-router-model) when the notice already sent them before the
// failover, and absent on streaming Responses, whose response starts before
// any attempt is prepared.
func goldenToolChoiceDowngradeScenarios() []goldenScenario {
	autoOnly := decision(providers.ProviderAnthropic, goldenAutoOnlyToolModel)
	autoOnlyOK := map[string][]goldenStep{providers.ProviderAnthropic: {goldenOK("application/json", goldenAnthropicJSON(goldenAutoOnlyToolModel, "Hello!"))}}
	rescue := withCandidates(autoOnly,
		map[string]string{goldenAutoOnlyToolModel: providers.ProviderAnthropic, goldenCompatModel: providers.ProviderFireworks},
		goldenAutoOnlyToolModel, goldenCompatModel)
	return []goldenScenario{
		{
			name: ingressAnthropic + "_nonstream_forced_tool_choice_downgrade_reported", ingress: ingressAnthropic,
			decisions: []router.Decision{autoOnly}, upstreams: autoOnlyOK,
			requests: []goldenRequest{{body: goldenForcedToolAnthropicBody}},
		},
		{
			name: ingressOpenAI + "_nonstream_forced_tool_choice_downgrade_reported", ingress: ingressOpenAI,
			decisions: []router.Decision{autoOnly}, upstreams: autoOnlyOK,
			requests: []goldenRequest{{body: goldenForcedToolOpenAIBody}},
		},
		{
			name: ingressOpenAI + "_stream_forced_tool_choice_downgrade_reported_before_eager_notice", ingress: ingressOpenAI,
			decisions: []router.Decision{autoOnly},
			upstreams: map[string][]goldenStep{providers.ProviderAnthropic: {goldenOK("text/event-stream", goldenAnthropicStream(goldenAutoOnlyToolModel, "Hello!"))}},
			requests:  []goldenRequest{{body: goldenForcedToolOpenAIStreamBody, headers: goldenOpencodeHarnessHeaders}},
		},
		{
			name: ingressResponses + "_stream_forced_tool_choice_downgrade_absent_once_stream_started", ingress: ingressResponses,
			decisions: []router.Decision{autoOnly},
			upstreams: map[string][]goldenStep{providers.ProviderAnthropic: {goldenOK("text/event-stream", goldenAnthropicStream(goldenAutoOnlyToolModel, "Hello!"))}},
			requests:  []goldenRequest{{body: goldenForcedToolResponsesStreamBody, headers: goldenCodexHeaders}},
		},
		{
			name: ingressOpenAI + "_stream_forced_tool_choice_downgrade_kept_when_headers_sent_before_rescue", ingress: ingressOpenAI,
			decisions: []router.Decision{rescue},
			upstreams: map[string][]goldenStep{
				providers.ProviderAnthropic: {goldenUpstreamError(529, goldenOverloadBody)},
				providers.ProviderFireworks: {compatOK(true, "rescued")},
			},
			requests: []goldenRequest{{body: goldenForcedToolOpenAIStreamBody, headers: goldenOpencodeHarnessHeaders}},
		},
		{
			name: ingressAnthropic + "_nonstream_forced_tool_choice_downgrade_cleared_on_rescue", ingress: ingressAnthropic,
			decisions: []router.Decision{rescue},
			upstreams: map[string][]goldenStep{
				providers.ProviderAnthropic: {goldenUpstreamError(529, goldenOverloadBody)},
				providers.ProviderFireworks: {compatOK(false, "rescued")},
			},
			requests: []goldenRequest{{body: goldenForcedToolAnthropicBody}},
		},
	}
}

func TestForcedToolChoiceDowngradeResponseHeader(t *testing.T) {
	t.Parallel()
	want := map[string]string{
		ingressAnthropic + "_nonstream_forced_tool_choice_downgrade_reported":                       "tool->auto",
		ingressOpenAI + "_nonstream_forced_tool_choice_downgrade_reported":                          "required->auto",
		ingressOpenAI + "_stream_forced_tool_choice_downgrade_reported_before_eager_notice":         "required->auto",
		ingressOpenAI + "_stream_forced_tool_choice_downgrade_kept_when_headers_sent_before_rescue": "required->auto",
		ingressResponses + "_stream_forced_tool_choice_downgrade_absent_once_stream_started":        "",
		ingressAnthropic + "_nonstream_forced_tool_choice_downgrade_cleared_on_rescue":              "",
	}
	for _, sc := range goldenToolChoiceDowngradeScenarios() {
		t.Run(sc.name, func(t *testing.T) {
			t.Parallel()
			h := newGoldenHarness(t, sc)
			served := h.serve(t, sc.ingress, sc.requests[0])
			require.Equal(t, 200, served.Response.Status, "response: %+v", served.Response.Body)
			got, present := served.Response.Headers["X-Router-Tool-Choice-Downgraded"]
			if want[sc.name] == "" {
				assert.False(t, present, "attempts: %+v", served.Attempts)
				return
			}
			assert.Equal(t, want[sc.name], got)
		})
	}
}
