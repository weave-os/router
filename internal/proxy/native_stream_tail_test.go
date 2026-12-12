package proxy_test

import (
	"net/http"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"weave-os/router/internal/providers"
	"weave-os/router/internal/router"
	"weave-os/router/internal/sse"
)

func TestNativeStreamTailDeliversCompleteRecords(t *testing.T) {
	const answer = "synthetic answer"
	chatBody := strings.Replace(goldenOpenAIBody(true), `"stream":true`, `"stream":true,"stream_options":{"include_usage":true}`, 1)
	// The fixture ends with usage followed by [DONE]. Drop only [DONE] so the
	// usage record is the unterminated tail under test.
	chatWithUsage := goldenCompatStream(goldenCompatWire, answer)
	require.Contains(t, chatWithUsage[len(chatWithUsage)-1], "[DONE]")
	chatWithUsage = chatWithUsage[:len(chatWithUsage)-1]
	for _, tc := range []struct {
		name, ingress, body, provider string
		decision                      router.Decision
		step                          goldenStep
		lastPayload                   string
	}{
		{name: "messages stop", ingress: ingressAnthropicHTTP, body: goldenAnthropicBody(true),
			provider: providers.ProviderAnthropic, decision: goldenAnthropicDecision,
			step: anthropicOK(true, answer), lastPayload: `{"type":"message_stop"}`},
		{name: "chat done", ingress: ingressOpenAIHTTP, body: chatBody,
			provider: providers.ProviderFireworks, decision: goldenCompatDecision,
			step: compatOK(true, answer), lastPayload: "[DONE]"},
		{name: "chat usage after the final choice", ingress: ingressOpenAIHTTP, body: chatBody,
			provider: providers.ProviderFireworks, decision: goldenCompatDecision,
			step:        goldenOK("text/event-stream", chatWithUsage),
			lastPayload: `"total_tokens":19`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			for _, ending := range []struct{ name, suffix string }{
				{"complete delimiter", "\n\n"}, {"no newline", ""}, {"single LF", "\n"}, {"single CRLF", "\r\n"},
			} {
				t.Run(ending.name, func(t *testing.T) {
					step := tc.step
					step.frames = append([]string(nil), step.frames...)
					last := len(step.frames) - 1
					tail := strings.TrimSuffix(step.frames[last], "\n\n")
					step.frames[last] = tail[:len(tail)-1]
					step.frames = append(step.frames, tail[len(tail)-1:]+ending.suffix)
					h := newGoldenHarness(t, goldenScenario{
						ingress: tc.ingress, decisions: []router.Decision{tc.decision},
						upstreams: map[string][]goldenStep{tc.provider: {step}},
					})
					trace := h.serve(t, tc.ingress, goldenRequest{body: tc.body})
					require.Equal(t, http.StatusOK, trace.Response.Status)
					require.Len(t, trace.Attempts, 1)
					assert.Nil(t, trace.DispatchError)
					assert.Contains(t, string(h.lastResponseBody), answer)
					assert.Equal(t, 1, countNativeTailRecords(h.lastResponseBody, tc.lastPayload))
				})
			}
		})
	}
}

func countNativeTailRecords(body []byte, want string) int {
	count := 0
	for {
		event, n := sse.SplitNext(body)
		if n == 0 {
			return count
		}
		_, data := sse.ParseEvent(event)
		if strings.Contains(string(data), want) {
			count++
		}
		body = body[n:]
	}
}
