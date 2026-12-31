package httputil_test

import (
	"context"
	"io"
	"net/http"
	"strings"
	"testing"
	"testing/iotest"
	"time"

	"weave-os/router/internal/providers"
	"weave-os/router/internal/providers/httputil"
	"weave-os/router/internal/timing"

	"github.com/stretchr/testify/require"
)

var eventStream = http.Header{"Content-Type": {"text/event-stream; charset=utf-8"}}

func sseFrame(payload string) string { return "data: " + payload + "\n\n" }

func observeStream(t *testing.T, family providers.TranslationFamily, endpoint providers.Endpoint, body io.Reader) (relayed string, hasOutput bool) {
	t.Helper()
	ctx, path := timing.WithCriticalPath(t.Context(), time.Now)
	attempt := timing.BeginUpstream(ctx)
	copied, err := io.ReadAll(httputil.ObserveOutput(body, attempt, eventStream, family, endpoint))
	require.NoError(t, err)
	attempt.End()
	return string(copied), path.Summary().HasOutput
}

func TestObserveOutputRecognizesClientVisibleFrames(t *testing.T) {
	chat, responses := providers.EndpointChatCompletions, providers.EndpointResponses
	cases := []struct {
		name     string
		family   providers.TranslationFamily
		endpoint providers.Endpoint
		silent   string
		output   string
	}{
		{"anthropic text", providers.FamilyAnthropic, chat, `{"type":"content_block_delta","delta":{"type":"thinking_delta","thinking":"plan"}}`, `{"type":"content_block_delta","delta":{"type":"text_delta","text":"hi"}}`},
		{"anthropic tool", providers.FamilyAnthropic, chat, `{"type":"content_block_start","content_block":{"type":"text","text":""}}`, `{"type":"content_block_start","content_block":{"type":"tool_use","name":"Read"}}`},
		{"chat text", providers.FamilyOpenAICompat, chat, `{"choices":[{"delta":{"role":"assistant","reasoning_content":"plan"}}]}`, `{"choices":[{"delta":{"content":"hi"}}]}`},
		{"chat tool", providers.FamilyOpenAICompat, chat, `{"choices":[{"delta":{},"finish_reason":"stop"}]}`, `{"choices":[{"delta":{"tool_calls":[{"index":0}]}}]}`},
		{"responses text", providers.FamilyOpenAICompat, responses, `{"type":"response.reasoning_summary_text.delta","delta":"plan"}`, `{"type":"response.output_text.delta","delta":"hi"}`},
		{"responses tool", providers.FamilyOpenAICompat, responses, `{"type":"response.output_item.added","item":{"type":"reasoning"}}`, `{"type":"response.output_item.added","item":{"type":"function_call"}}`},
		{"gemini text", providers.FamilyGemini, chat, `{"candidates":[{"content":{"parts":[{"text":"plan","thought":true}]}}]}`, `{"candidates":[{"content":{"parts":[{"text":"hi"}]}}]}`},
		{"gemini tool", providers.FamilyGemini, chat, `{"usageMetadata":{"totalTokenCount":1}}`, `{"candidates":[{"content":{"parts":[{"functionCall":{"name":"read"}}]}}]}`},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			silent := sseFrame(tc.silent)
			relayed, hasOutput := observeStream(t, tc.family, tc.endpoint, strings.NewReader(silent))
			require.False(t, hasOutput)
			require.Equal(t, silent, relayed)

			full := silent + sseFrame(tc.output)
			relayed, hasOutput = observeStream(t, tc.family, tc.endpoint, iotest.OneByteReader(strings.NewReader(full)))
			require.True(t, hasOutput, "frames split across reads must still be recognized")
			require.Equal(t, full, relayed)
		})
	}
}

func TestObserveOutputSurvivesLongReasoningAndOversizedFrames(t *testing.T) {
	reasoning := strings.Repeat(sseFrame(`{"choices":[{"delta":{"reasoning_content":"thinking"}}]}`), 5000)
	oversized := sseFrame(`{"type":"response.created","instructions":"` + strings.Repeat("x", 300*1024) + `"}`)
	full := reasoning + oversized + sseFrame(`{"choices":[{"delta":{"content":"hi"}}]}`)

	relayed, hasOutput := observeStream(t, providers.FamilyOpenAICompat, providers.EndpointChatCompletions, strings.NewReader(full))
	require.True(t, hasOutput)
	require.Equal(t, full, relayed)
}

func TestObserveOutputReturnsTheOriginalBodyWhenItCannotObserve(t *testing.T) {
	body := strings.NewReader("{}")
	untraced := timing.BeginUpstream(context.Background())
	require.Same(t, body, httputil.ObserveOutput(body, untraced, eventStream, providers.FamilyAnthropic, providers.EndpointChatCompletions))

	ctx, _ := timing.WithCriticalPath(t.Context(), time.Now)
	buffered := http.Header{"Content-Type": {"application/json"}}
	require.Same(t, body, httputil.ObserveOutput(body, timing.BeginUpstream(ctx), buffered, providers.FamilyAnthropic, providers.EndpointChatCompletions))
}
