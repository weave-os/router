package proxy_test

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"weave-os/router/internal/providers"
	"weave-os/router/internal/requestcontext"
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
					assert.Len(t, trace.Billing, 1)
					assert.Len(t, trace.Telemetry, 1)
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
		_, data := sse.ParseJSONEvent(event)
		if strings.Contains(string(data), want) {
			count++
		}
		body = body[n:]
	}
}

func TestNativeStreamJSONSettlement(t *testing.T) {
	body := strings.Join(goldenAnthropicJSON(goldenAnthropicModel, strings.Repeat("x", 70000)), "")
	body = strings.Replace(body, "{", "{\n\n", 1)
	for _, tc := range []struct {
		name  string
		steps []goldenStep
	}{
		{"chunked JSON", []goldenStep{goldenOK("application/json; charset=utf-8", []string{body[:4096], body[4096:]})}},
		{"split leading whitespace", []goldenStep{goldenOK("application/json", []string{"\n\n", body})}},
		{"retry truncated JSON before commit", []goldenStep{goldenOK("application/json", []string{body[:4096]}), anthropicOK(false, "recovered")}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			h := newGoldenHarness(t, goldenScenario{
				ingress: ingressAnthropicHTTP, decisions: []router.Decision{goldenAnthropicDecision},
				upstreams: map[string][]goldenStep{providers.ProviderAnthropic: tc.steps},
			})
			trace := h.serve(t, ingressAnthropicHTTP, goldenRequest{body: goldenAnthropicBody(true)})
			require.Len(t, trace.Attempts, len(tc.steps))
			require.Nil(t, trace.DispatchError)
			require.Len(t, trace.Billing, 1)
			require.Len(t, trace.Telemetry, 1)
			row, ok := trace.Telemetry[0].(map[string]any)
			require.True(t, ok)
			assert.EqualValues(t, 7, row["OutputTokens"])
			want := strings.Join(tc.steps[len(tc.steps)-1].frames, "")
			require.Len(t, h.lastResponseBody, len(want))
			assert.JSONEq(t, want, string(h.lastResponseBody))
		})
	}
}

type failedNativeDelivery struct {
	*httptest.ResponseRecorder
	failOn   string
	failures int
}

func (w *failedNativeDelivery) FlushError() error {
	if w.failOn == "flush" && w.Body.Len() > 0 {
		w.failures++
		return io.ErrShortWrite
	}
	w.Flush()
	return nil
}

func (w *failedNativeDelivery) Write(p []byte) (int, error) {
	if strings.Contains(string(p), w.failOn) {
		w.failures++
		return 0, nil
	}
	return w.ResponseRecorder.Write(p)
}

func TestNativeStreamDeliveryFailureSettlement(t *testing.T) {
	stream := anthropicOK(true, "answer")
	last := len(stream.frames) - 1
	stream.frames[last] = strings.TrimSuffix(stream.frames[last], "\n\n")
	chat := compatOK(true, "answer")
	chat.frames[len(chat.frames)-1] = "data: [DONE]"
	for _, tc := range []struct {
		name    string
		step    goldenStep
		failOn  string
		ingress string
	}{
		{"final SSE record", stream, "message_stop", ingressAnthropic},
		{"chat sentinel", chat, "[DONE]", ingressOpenAI},
		{"JSON", anthropicOK(false, "answer"), "answer", ingressAnthropic},
		{"JSON flush", anthropicOK(false, "answer"), "flush", ingressAnthropic},
		{"chat JSON flush", compatOK(false, "answer"), "flush", ingressOpenAI},
	} {
		t.Run(tc.name, func(t *testing.T) {
			decision, body := goldenAnthropicDecision, goldenAnthropicBody(true)
			if tc.ingress == ingressOpenAI {
				decision, body = goldenCompatDecision, goldenOpenAIBody(true)
			}
			h := newGoldenHarness(t, goldenScenario{
				ingress: tc.ingress, decisions: []router.Decision{decision},
				upstreams: map[string][]goldenStep{decision.Provider: {tc.step}},
			})
			ctx := context.WithValue(t.Context(), requestcontext.APIKeyIDContextKey{}, "golden-key")
			ctx = context.WithValue(ctx, requestcontext.InstallationIDContextKey{}, goldenInstallationID)
			ctx = context.WithValue(ctx, requestcontext.ExternalIDContextKey{}, "golden-org")
			surface := goldenIngressSurfaces[tc.ingress]
			req := httptest.NewRequestWithContext(ctx, http.MethodPost, surface.path, strings.NewReader(body))
			w := &failedNativeDelivery{ResponseRecorder: httptest.NewRecorder(), failOn: tc.failOn}
			err := surface.serve(h.svc, ctx, []byte(body), w, req)
			require.ErrorIs(t, err, io.ErrShortWrite)
			assert.Equal(t, 1, w.failures)
			h.awaitTelemetry(t, 0)
			h.rec.mu.Lock()
			defer h.rec.mu.Unlock()
			require.Len(t, h.rec.attempts, 1)
			require.Len(t, h.rec.telemetry, 1)
			assert.Empty(t, h.rec.debits)
			row, ok := h.rec.telemetry[0].(map[string]any)
			require.True(t, ok)
			assert.EqualValues(t, 7, row["OutputTokens"])
			assert.Empty(t, row["UpstreamStatusCode"])
			if tc.name == "JSON" {
				assert.Empty(t, w.Body.String())
			}
		})
	}
}

func TestNativeChatStreamJSONBeforeAndAfterPrelude(t *testing.T) {
	step := compatOK(false, "chat answer")
	for _, marker := range []string{"off", "on"} {
		t.Run(marker, func(t *testing.T) {
			h := newGoldenHarness(t, goldenScenario{
				ingress: ingressOpenAI, decisions: []router.Decision{goldenCompatDecision},
				upstreams: map[string][]goldenStep{providers.ProviderFireworks: {step}},
			})
			trace := h.serve(t, ingressOpenAI, goldenRequest{body: goldenOpenAIBody(true), headers: map[string]string{"X-Weave-Routing-Marker": marker, "User-Agent": goldenCodexUserAgent}})
			require.Len(t, trace.Telemetry, 1)
			if marker == "off" {
				require.Nil(t, trace.DispatchError)
				require.Len(t, trace.Billing, 1)
				assert.JSONEq(t, step.frames[0], string(h.lastResponseBody))
			} else {
				require.NotNil(t, trace.DispatchError)
				assert.Empty(t, trace.Billing)
				assert.NotContains(t, string(h.lastResponseBody), "chat answer")
			}
		})
	}
}
