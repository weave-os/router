package proxy_test

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"

	"weave-os/router/internal/conversation"
	"weave-os/router/internal/dispatch"
	"weave-os/router/internal/providers"
	"weave-os/router/internal/proxy"
	"weave-os/router/internal/requestcontext"
	"weave-os/router/internal/router"
	"weave-os/router/internal/router/hmm"
	"weave-os/router/internal/translate"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/tidwall/gjson"
)

type memoryFirstRoutedClaimer struct {
	mu      sync.Mutex
	claimed map[string]bool
	calls   []string
}

func newMemoryFirstRoutedClaimer() *memoryFirstRoutedClaimer {
	return &memoryFirstRoutedClaimer{claimed: make(map[string]bool)}
}

func (c *memoryFirstRoutedClaimer) ClaimFirstRoutedPrompt(_ context.Context, apiKeyID string) (bool, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.calls = append(c.calls, apiKeyID)
	if c.claimed[apiKeyID] {
		return false, nil
	}
	c.claimed[apiKeyID] = true
	return true, nil
}

func (c *memoryFirstRoutedClaimer) ReleaseFirstRoutedPrompt(_ context.Context, apiKeyID string) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	delete(c.claimed, apiKeyID)
	return nil
}

func newFirstRoutedTestService(providerName, model string, fp *fakeProvider, claimer conversation.FirstRoutedPromptClaimer) *proxy.Service {
	fr := &fakeRouter{decision: router.Decision{Provider: providerName, Model: model, Reason: "test"}}
	svc := proxy.WithStrategyPorts(
		proxy.NewService(fr, dispatch.NewClients(map[string]providers.Client{providerName: fp}), nil, nil, false, providerName, model, nil),
		hmm.ServingPorts(),
	)
	return proxy.WithDeps(svc, proxy.Deps{
		Conversation: conversation.Config{FirstRoutedPromptClaimer: claimer},
	})
}

func firstRoutedCtx(apiKeyID string) context.Context {
	ctx := context.WithValue(context.Background(), requestcontext.APIKeyIDContextKey{}, apiKeyID)
	return context.WithValue(ctx, requestcontext.InstallationHideTerminalSurfacesContextKey{}, true)
}

func countFirstRoutedConfirmations(s string) int {
	return strings.Count(s, translate.FirstRoutedPromptConfirmation)
}

func TestFirstRoutedPrompt_AnthropicStreamingAndNonStreaming(t *testing.T) {
	const confirmation = "✦ You are now being routed by Weave Router."

	t.Run("streaming fires once per key even when markers are suppressed", func(t *testing.T) {
		claimer := newMemoryFirstRoutedClaimer()
		fp := &fakeProvider{
			proxyResponse: func(w http.ResponseWriter) {
				w.Header().Set("Content-Type", "text/event-stream")
				w.WriteHeader(http.StatusOK)
				_, _ = w.Write([]byte(
					"event: message_start\ndata: {\"type\":\"message_start\",\"message\":{\"id\":\"msg_1\",\"type\":\"message\",\"role\":\"assistant\",\"content\":[],\"model\":\"claude-sonnet-4-6\",\"stop_reason\":null,\"stop_sequence\":null,\"usage\":{\"input_tokens\":5,\"output_tokens\":0}}}\n\n" +
						"event: content_block_start\ndata: {\"type\":\"content_block_start\",\"index\":0,\"content_block\":{\"type\":\"text\",\"text\":\"\"}}\n\n" +
						"event: content_block_delta\ndata: {\"type\":\"content_block_delta\",\"index\":0,\"delta\":{\"type\":\"text_delta\",\"text\":\"Hello!\"}}\n\n" +
						"event: content_block_stop\ndata: {\"type\":\"content_block_stop\",\"index\":0}\n\n" +
						"event: message_delta\ndata: {\"type\":\"message_delta\",\"delta\":{\"stop_reason\":\"end_turn\",\"stop_sequence\":null},\"usage\":{\"output_tokens\":4}}\n\n" +
						"event: message_stop\ndata: {\"type\":\"message_stop\"}\n\n",
				))
			},
		}
		svc := newFirstRoutedTestService(providers.ProviderAnthropic, "claude-sonnet-4-6", fp, claimer)
		body := []byte(`{"model":"claude-sonnet-4-6","max_tokens":1024,"stream":true,"messages":[{"role":"user","content":"hi"}]}`)

		req1 := httptest.NewRequestWithContext(t.Context(), http.MethodPost, "/v1/messages", nil)
		req1.Header.Set("X-Weave-Routing-Marker", "off")
		rec1 := httptest.NewRecorder()
		require.NoError(t, svc.ProxyMessages(firstRoutedCtx("key-a"), body, rec1, req1))
		resp1 := rec1.Body.String()
		assert.Equal(t, 2, countFirstRoutedConfirmations(resp1), "first routed prompt must confirm at both start and end: %s", resp1)
		firstIdx := strings.Index(resp1, confirmation)
		helloIdx := strings.Index(resp1, "Hello!")
		lastIdx := strings.LastIndex(resp1, confirmation)
		assert.Less(t, firstIdx, helloIdx, "start confirmation must precede response body")
		assert.Less(t, helloIdx, lastIdx, "end confirmation must follow response body")

		req2 := httptest.NewRequestWithContext(t.Context(), http.MethodPost, "/v1/messages", nil)
		req2.Header.Set("X-Weave-Routing-Marker", "off")
		rec2 := httptest.NewRecorder()
		require.NoError(t, svc.ProxyMessages(firstRoutedCtx("key-a"), body, rec2, req2))
		assert.NotContains(t, rec2.Body.String(), confirmation, "second turn on same key must not repeat confirmation")

		req3 := httptest.NewRequestWithContext(t.Context(), http.MethodPost, "/v1/messages", nil)
		req3.Header.Set("X-Weave-Routing-Marker", "off")
		rec3 := httptest.NewRecorder()
		require.NoError(t, svc.ProxyMessages(firstRoutedCtx("key-b"), body, rec3, req3))
		assert.Equal(t, 2, countFirstRoutedConfirmations(rec3.Body.String()), "different API key must receive its own first-prompt confirmation")
	})

	t.Run("non-streaming fires once per key even when markers are suppressed", func(t *testing.T) {
		claimer := newMemoryFirstRoutedClaimer()
		fp := &fakeProvider{
			proxyResponse: func(w http.ResponseWriter) {
				w.Header().Set("Content-Type", "application/json")
				w.WriteHeader(http.StatusOK)
				_, _ = w.Write([]byte(`{"id":"msg_ns","type":"message","role":"assistant","model":"claude-sonnet-4-6","content":[{"type":"text","text":"Hello non-stream."}],"stop_reason":"end_turn","usage":{"input_tokens":5,"output_tokens":4}}`))
			},
		}
		svc := newFirstRoutedTestService(providers.ProviderAnthropic, "claude-sonnet-4-6", fp, claimer)
		body := []byte(`{"model":"claude-sonnet-4-6","max_tokens":1024,"stream":false,"messages":[{"role":"user","content":"hi"}]}`)

		req1 := httptest.NewRequestWithContext(t.Context(), http.MethodPost, "/v1/messages", nil)
		req1.Header.Set("X-Weave-Routing-Marker", "off")
		rec1 := httptest.NewRecorder()
		require.NoError(t, svc.ProxyMessages(firstRoutedCtx("key-ns"), body, rec1, req1))
		text := gjson.GetBytes(rec1.Body.Bytes(), "content.0.text").String()
		assert.True(t, strings.HasPrefix(text, translate.FirstRoutedPromptPrefix), "got: %q", text)
		assert.True(t, strings.HasSuffix(text, translate.FirstRoutedPromptSuffix), "got: %q", text)
		assert.Contains(t, text, "Hello non-stream.")

		req2 := httptest.NewRequestWithContext(t.Context(), http.MethodPost, "/v1/messages", nil)
		rec2 := httptest.NewRecorder()
		require.NoError(t, svc.ProxyMessages(firstRoutedCtx("key-ns"), body, rec2, req2))
		assert.Equal(t, "Hello non-stream.", gjson.GetBytes(rec2.Body.Bytes(), "content.0.text").String())
	})
}

func TestFirstRoutedPrompt_OpenAIChatStreamingAndNonStreaming(t *testing.T) {
	const confirmation = "✦ You are now being routed by Weave Router."

	t.Run("streaming", func(t *testing.T) {
		claimer := newMemoryFirstRoutedClaimer()
		fp := &fakeProvider{
			proxyResponse: func(w http.ResponseWriter) {
				w.Header().Set("Content-Type", "text/event-stream")
				w.WriteHeader(http.StatusOK)
				_, _ = w.Write([]byte(
					"data: {\"id\":\"chatcmpl_1\",\"object\":\"chat.completion.chunk\",\"created\":1,\"model\":\"gpt-5.4\",\"choices\":[{\"index\":0,\"delta\":{\"role\":\"assistant\",\"content\":\"Hello chat!\"},\"finish_reason\":null}]}\n\n" +
						"data: {\"id\":\"chatcmpl_1\",\"object\":\"chat.completion.chunk\",\"created\":1,\"model\":\"gpt-5.4\",\"choices\":[{\"index\":0,\"delta\":{},\"finish_reason\":\"stop\"}]}\n\n" +
						"data: [DONE]\n\n",
				))
			},
		}
		svc := newFirstRoutedTestService(providers.ProviderOpenRouter, "gpt-4.1", fp, claimer)
		body := []byte(`{"model":"gpt-4.1","stream":true,"messages":[{"role":"user","content":"hi"}]}`)

		req1 := httptest.NewRequestWithContext(t.Context(), http.MethodPost, "/v1/chat/completions", nil)
		req1.Header.Set("X-Weave-Routing-Marker", "off")
		rec1 := httptest.NewRecorder()
		require.NoError(t, svc.ProxyOpenAIChatCompletion(firstRoutedCtx("key-chat-s"), body, rec1, req1))
		resp1 := rec1.Body.String()
		assert.Equal(t, 2, countFirstRoutedConfirmations(resp1), "resp: %s", resp1)
		assert.Less(t, strings.Index(resp1, confirmation), strings.Index(resp1, "Hello chat!"))
		assert.Less(t, strings.Index(resp1, "Hello chat!"), strings.LastIndex(resp1, confirmation))

		req2 := httptest.NewRequestWithContext(t.Context(), http.MethodPost, "/v1/chat/completions", nil)
		rec2 := httptest.NewRecorder()
		require.NoError(t, svc.ProxyOpenAIChatCompletion(firstRoutedCtx("key-chat-s"), body, rec2, req2))
		assert.NotContains(t, rec2.Body.String(), confirmation)
	})

	t.Run("non-streaming", func(t *testing.T) {
		claimer := newMemoryFirstRoutedClaimer()
		fp := &fakeProvider{
			proxyResponse: func(w http.ResponseWriter) {
				w.Header().Set("Content-Type", "application/json")
				w.WriteHeader(http.StatusOK)
				_, _ = w.Write([]byte(`{"id":"chatcmpl_ns","object":"chat.completion","model":"gpt-5.4","choices":[{"index":0,"message":{"role":"assistant","content":"Hello chat ns."},"finish_reason":"stop"}],"usage":{"prompt_tokens":5,"completion_tokens":4,"total_tokens":9}}`))
			},
		}
		svc := newFirstRoutedTestService(providers.ProviderOpenRouter, "gpt-4.1", fp, claimer)
		body := []byte(`{"model":"gpt-4.1","stream":false,"messages":[{"role":"user","content":"hi"}]}`)

		req1 := httptest.NewRequestWithContext(t.Context(), http.MethodPost, "/v1/chat/completions", nil)
		req1.Header.Set("X-Weave-Routing-Marker", "off")
		rec1 := httptest.NewRecorder()
		require.NoError(t, svc.ProxyOpenAIChatCompletion(firstRoutedCtx("key-chat-ns"), body, rec1, req1))
		text := gjson.GetBytes(rec1.Body.Bytes(), "choices.0.message.content").String()
		assert.True(t, strings.HasPrefix(text, translate.FirstRoutedPromptPrefix), "got: %q", text)
		assert.True(t, strings.HasSuffix(text, translate.FirstRoutedPromptSuffix), "got: %q", text)
		assert.Contains(t, text, "Hello chat ns.")
	})
}

func TestFirstRoutedPrompt_OpenAIResponsesStreamingAndNonStreaming(t *testing.T) {
	const confirmation = "✦ You are now being routed by Weave Router."

	t.Run("streaming native responses", func(t *testing.T) {
		claimer := newMemoryFirstRoutedClaimer()
		fp := &fakeProvider{
			proxyResponse: func(w http.ResponseWriter) {
				w.Header().Set("Content-Type", "text/event-stream")
				w.WriteHeader(http.StatusOK)
				_, _ = w.Write([]byte(
					"event: response.created\ndata: {\"type\":\"response.created\",\"sequence_number\":0,\"response\":{\"id\":\"resp_1\",\"object\":\"response\",\"status\":\"in_progress\",\"model\":\"gpt-5.4\",\"output\":[]}}\n\n" +
						"event: response.output_item.added\ndata: {\"type\":\"response.output_item.added\",\"sequence_number\":1,\"output_index\":0,\"item\":{\"id\":\"msg_1\",\"type\":\"message\",\"status\":\"in_progress\",\"role\":\"assistant\",\"content\":[]}}\n\n" +
						"event: response.content_part.added\ndata: {\"type\":\"response.content_part.added\",\"sequence_number\":2,\"item_id\":\"msg_1\",\"output_index\":0,\"content_index\":0,\"part\":{\"type\":\"output_text\",\"text\":\"\",\"annotations\":[]}}\n\n" +
						"event: response.output_text.delta\ndata: {\"type\":\"response.output_text.delta\",\"sequence_number\":3,\"item_id\":\"msg_1\",\"output_index\":0,\"content_index\":0,\"delta\":\"Hello responses!\"}\n\n" +
						"event: response.output_text.done\ndata: {\"type\":\"response.output_text.done\",\"sequence_number\":4,\"item_id\":\"msg_1\",\"output_index\":0,\"content_index\":0,\"text\":\"Hello responses!\"}\n\n" +
						"event: response.content_part.done\ndata: {\"type\":\"response.content_part.done\",\"sequence_number\":5,\"item_id\":\"msg_1\",\"output_index\":0,\"content_index\":0,\"part\":{\"type\":\"output_text\",\"text\":\"Hello responses!\",\"annotations\":[]}}\n\n" +
						"event: response.output_item.done\ndata: {\"type\":\"response.output_item.done\",\"sequence_number\":6,\"output_index\":0,\"item\":{\"id\":\"msg_1\",\"type\":\"message\",\"status\":\"completed\",\"role\":\"assistant\",\"content\":[{\"type\":\"output_text\",\"text\":\"Hello responses!\",\"annotations\":[]}]}}\n\n" +
						"event: response.completed\ndata: {\"type\":\"response.completed\",\"sequence_number\":7,\"response\":{\"id\":\"resp_1\",\"object\":\"response\",\"status\":\"completed\",\"model\":\"gpt-5.4\",\"output\":[{\"id\":\"msg_1\",\"type\":\"message\",\"status\":\"completed\",\"role\":\"assistant\",\"content\":[{\"type\":\"output_text\",\"text\":\"Hello responses!\",\"annotations\":[]}]}]}}\n\n",
				))
			},
		}
		svc := newFirstRoutedTestService(providers.ProviderOpenAI, "gpt-5.4", fp, claimer)
		body := []byte(`{"model":"gpt-5.4","stream":true,"input":[{"type":"message","role":"user","content":"hi"}]}`)

		req1 := httptest.NewRequestWithContext(t.Context(), http.MethodPost, "/v1/responses", nil)
		req1.Header.Set("X-Weave-Routing-Marker", "off")
		rec1 := httptest.NewRecorder()
		require.NoError(t, svc.ProxyOpenAIResponses(firstRoutedCtx("key-resp-s"), body, rec1, req1))
		resp1 := rec1.Body.String()
		assert.Contains(t, resp1, confirmation)
		assert.Less(t, strings.Index(resp1, confirmation), strings.Index(resp1, "Hello responses!"))
		assert.Less(t, strings.Index(resp1, "Hello responses!"), strings.LastIndex(resp1, confirmation))

		req2 := httptest.NewRequestWithContext(t.Context(), http.MethodPost, "/v1/responses", nil)
		rec2 := httptest.NewRecorder()
		require.NoError(t, svc.ProxyOpenAIResponses(firstRoutedCtx("key-resp-s"), body, rec2, req2))
		assert.NotContains(t, rec2.Body.String(), confirmation)
	})

	t.Run("non-streaming native responses", func(t *testing.T) {
		claimer := newMemoryFirstRoutedClaimer()
		fp := &fakeProvider{
			proxyResponse: func(w http.ResponseWriter) {
				w.Header().Set("Content-Type", "application/json")
				w.WriteHeader(http.StatusOK)
				_, _ = w.Write([]byte(`{"id":"resp_ns","object":"response","status":"completed","model":"gpt-5.4","output":[{"id":"msg_1","type":"message","status":"completed","role":"assistant","content":[{"type":"output_text","text":"Hello responses ns.","annotations":[]}]}]}`))
			},
		}
		svc := newFirstRoutedTestService(providers.ProviderOpenAI, "gpt-5.4", fp, claimer)
		body := []byte(`{"model":"gpt-5.4","stream":false,"input":[{"type":"message","role":"user","content":"hi"}]}`)

		req1 := httptest.NewRequestWithContext(t.Context(), http.MethodPost, "/v1/responses", nil)
		req1.Header.Set("X-Weave-Routing-Marker", "off")
		rec1 := httptest.NewRecorder()
		require.NoError(t, svc.ProxyOpenAIResponses(firstRoutedCtx("key-resp-ns"), body, rec1, req1))
		text := gjson.GetBytes(rec1.Body.Bytes(), "output.0.content.0.text").String()
		assert.True(t, strings.HasPrefix(text, translate.FirstRoutedPromptPrefix), "got: %q", text)
		assert.Contains(t, text, "Hello responses ns.")
		assert.True(t, strings.HasSuffix(text, translate.FirstRoutedPromptSuffix), "got: %q", text)
	})
}

func TestFirstRoutedPrompt_GeminiStreamingAndNonStreaming(t *testing.T) {
	const confirmation = "✦ You are now being routed by Weave Router."

	t.Run("streaming", func(t *testing.T) {
		claimer := newMemoryFirstRoutedClaimer()
		fp := &fakeProvider{
			proxyResponse: func(w http.ResponseWriter) {
				w.Header().Set("Content-Type", "text/event-stream")
				w.WriteHeader(http.StatusOK)
				_, _ = w.Write([]byte(
					"data: {\"candidates\":[{\"content\":{\"role\":\"model\",\"parts\":[{\"text\":\"Hello gemini!\"}]},\"index\":0}]}\n\n" +
						"data: {\"candidates\":[{\"content\":{\"role\":\"model\",\"parts\":[]},\"finishReason\":\"STOP\",\"index\":0}]}\n\n",
				))
			},
		}
		svc := newFirstRoutedTestService(providers.ProviderGoogle, router.ModelGemini4Argon, fp, claimer)
		body := []byte(`{"model":"` + router.ModelGemini4Argon + `","stream":true,"contents":[{"role":"user","parts":[{"text":"hi"}]}]}`)

		req1 := httptest.NewRequestWithContext(t.Context(), http.MethodPost, "/v1beta/models/"+router.ModelGemini4Argon+":streamGenerateContent?alt=sse", nil)
		req1.Header.Set("X-Weave-Routing-Marker", "off")
		rec1 := httptest.NewRecorder()
		require.NoError(t, svc.ProxyGeminiGenerateContent(firstRoutedCtx("key-gem-s"), body, rec1, req1))
		resp1 := rec1.Body.String()
		assert.Equal(t, 2, countFirstRoutedConfirmations(resp1), "resp: %s", resp1)
		assert.Less(t, strings.Index(resp1, confirmation), strings.Index(resp1, "Hello gemini!"))
		assert.Less(t, strings.Index(resp1, "Hello gemini!"), strings.LastIndex(resp1, confirmation))

		req2 := httptest.NewRequestWithContext(t.Context(), http.MethodPost, "/v1beta/models/"+router.ModelGemini4Argon+":streamGenerateContent?alt=sse", nil)
		rec2 := httptest.NewRecorder()
		require.NoError(t, svc.ProxyGeminiGenerateContent(firstRoutedCtx("key-gem-s"), body, rec2, req2))
		assert.NotContains(t, rec2.Body.String(), confirmation)
	})

	t.Run("non-streaming", func(t *testing.T) {
		claimer := newMemoryFirstRoutedClaimer()
		fp := &fakeProvider{
			proxyResponse: func(w http.ResponseWriter) {
				w.Header().Set("Content-Type", "application/json")
				w.WriteHeader(http.StatusOK)
				_, _ = w.Write([]byte(`{"candidates":[{"content":{"role":"model","parts":[{"text":"Hello gemini ns."}]},"finishReason":"STOP"}]}`))
			},
		}
		svc := newFirstRoutedTestService(providers.ProviderGoogle, router.ModelGemini4Argon, fp, claimer)
		body := []byte(`{"contents":[{"role":"user","parts":[{"text":"hi"}]}]}`)

		req1 := httptest.NewRequestWithContext(t.Context(), http.MethodPost, "/v1beta/models/"+router.ModelGemini4Argon+":generateContent", nil)
		req1.Header.Set("X-Weave-Routing-Marker", "off")
		rec1 := httptest.NewRecorder()
		require.NoError(t, svc.ProxyGeminiGenerateContent(firstRoutedCtx("key-gem-ns"), body, rec1, req1))
		text := gjson.GetBytes(rec1.Body.Bytes(), "candidates.0.content.parts.0.text").String()
		assert.True(t, strings.HasPrefix(text, translate.FirstRoutedPromptPrefix), "got: %q", text)
		assert.True(t, strings.HasSuffix(text, translate.FirstRoutedPromptSuffix), "got: %q", text)
		assert.Contains(t, text, "Hello gemini ns.")
	})
}

func TestFirstRoutedPrompt_SkipsBackgroundProbeAndStillFiresOnFirstMainTurn(t *testing.T) {
	const confirmation = "✦ You are now being routed by Weave Router."
	claimer := newMemoryFirstRoutedClaimer()
	fp := &fakeProvider{
		proxyResponse: func(w http.ResponseWriter) {
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write([]byte(`{"id":"msg_1","type":"message","role":"assistant","model":"claude-sonnet-4-6","content":[{"type":"text","text":"pong"}],"stop_reason":"end_turn","usage":{"input_tokens":5,"output_tokens":2}}`))
		},
	}
	svc := newFirstRoutedTestService(providers.ProviderAnthropic, "claude-sonnet-4-6", fp, claimer)

	probeBody := []byte(`{"model":"claude-sonnet-4-6","max_tokens":1,"stream":false,"messages":[{"role":"user","content":"quota"}]}`)
	probeReq := httptest.NewRequestWithContext(t.Context(), http.MethodPost, "/v1/messages", nil)
	probeRec := httptest.NewRecorder()
	require.NoError(t, svc.ProxyMessages(firstRoutedCtx("key-probe"), probeBody, probeRec, probeReq))
	assert.Equal(t, "pong", gjson.GetBytes(probeRec.Body.Bytes(), "content.0.text").String(), "probe must not get confirmation")

	mainBody := []byte(`{"model":"claude-sonnet-4-6","max_tokens":1024,"stream":false,"messages":[{"role":"user","content":"hello"}]}`)
	mainReq := httptest.NewRequestWithContext(t.Context(), http.MethodPost, "/v1/messages", nil)
	mainRec := httptest.NewRecorder()
	require.NoError(t, svc.ProxyMessages(firstRoutedCtx("key-probe"), mainBody, mainRec, mainReq))
	text := gjson.GetBytes(mainRec.Body.Bytes(), "content.0.text").String()
	assert.Contains(t, text, confirmation, "first real user turn after probe must still get confirmation")
	assert.Equal(t, 2, countFirstRoutedConfirmations(text))
}

func TestFirstRoutedPrompt_SkipsStructuredOutputAndReleasesFailedTurn(t *testing.T) {
	const confirmation = "✦ You are now being routed by Weave Router."

	t.Run("structured output is left untouched and does not consume claim", func(t *testing.T) {
		claimer := newMemoryFirstRoutedClaimer()
		callCount := 0
		fp := &fakeProvider{
			proxyResponse: func(w http.ResponseWriter) {
				callCount++
				w.Header().Set("Content-Type", "application/json")
				w.WriteHeader(http.StatusOK)
				if callCount == 1 {
					_, _ = w.Write([]byte(`{"id":"chatcmpl_so","object":"chat.completion","model":"gpt-4.1","choices":[{"index":0,"message":{"role":"assistant","content":"{\"ok\":true}"},"finish_reason":"stop"}],"usage":{"prompt_tokens":5,"completion_tokens":4,"total_tokens":9}}`))
					return
				}
				_, _ = w.Write([]byte(`{"id":"chatcmpl_prose","object":"chat.completion","model":"gpt-4.1","choices":[{"index":0,"message":{"role":"assistant","content":"Hello after JSON."},"finish_reason":"stop"}],"usage":{"prompt_tokens":5,"completion_tokens":4,"total_tokens":9}}`))
			},
		}
		svc := newFirstRoutedTestService(providers.ProviderOpenRouter, "gpt-4.1", fp, claimer)

		soBody := []byte(`{"model":"gpt-4.1","stream":false,"response_format":{"type":"json_object"},"messages":[{"role":"user","content":"return json"}]}`)
		soReq := httptest.NewRequestWithContext(t.Context(), http.MethodPost, "/v1/chat/completions", nil)
		soRec := httptest.NewRecorder()
		require.NoError(t, svc.ProxyOpenAIChatCompletion(firstRoutedCtx("key-so"), soBody, soRec, soReq))
		assert.Equal(t, `{"ok":true}`, gjson.GetBytes(soRec.Body.Bytes(), "choices.0.message.content").String())

		proseBody := []byte(`{"model":"gpt-4.1","stream":false,"messages":[{"role":"user","content":"hi"}]}`)
		proseReq := httptest.NewRequestWithContext(t.Context(), http.MethodPost, "/v1/chat/completions", nil)
		proseRec := httptest.NewRecorder()
		require.NoError(t, svc.ProxyOpenAIChatCompletion(firstRoutedCtx("key-so"), proseBody, proseRec, proseReq))
		text := gjson.GetBytes(proseRec.Body.Bytes(), "choices.0.message.content").String()
		assert.True(t, strings.HasPrefix(text, translate.FirstRoutedPromptPrefix), "got: %q", text)
		assert.True(t, strings.HasSuffix(text, translate.FirstRoutedPromptSuffix), "got: %q", text)
	})

	t.Run("explicit plain text response_format still receives activation", func(t *testing.T) {
		claimer := newMemoryFirstRoutedClaimer()
		fp := &fakeProvider{
			proxyResponse: func(w http.ResponseWriter) {
				w.Header().Set("Content-Type", "application/json")
				w.WriteHeader(http.StatusOK)
				_, _ = w.Write([]byte(`{"id":"chatcmpl_text","object":"chat.completion","model":"gpt-4.1","choices":[{"index":0,"message":{"role":"assistant","content":"Plain text reply."},"finish_reason":"stop"}],"usage":{"prompt_tokens":5,"completion_tokens":4,"total_tokens":9}}`))
			},
		}
		svc := newFirstRoutedTestService(providers.ProviderOpenRouter, "gpt-4.1", fp, claimer)
		body := []byte(`{"model":"gpt-4.1","stream":false,"response_format":{"type":"text"},"messages":[{"role":"user","content":"hi"}]}`)
		req := httptest.NewRequestWithContext(t.Context(), http.MethodPost, "/v1/chat/completions", nil)
		rec := httptest.NewRecorder()
		require.NoError(t, svc.ProxyOpenAIChatCompletion(firstRoutedCtx("key-text-rf"), body, rec, req))
		text := gjson.GetBytes(rec.Body.Bytes(), "choices.0.message.content").String()
		assert.True(t, strings.HasPrefix(text, translate.FirstRoutedPromptPrefix), "got: %q", text)
		assert.Contains(t, text, "Plain text reply.")
		assert.True(t, strings.HasSuffix(text, translate.FirstRoutedPromptSuffix), "got: %q", text)
	})

	t.Run("failed non-streaming turn releases claim for next successful turn", func(t *testing.T) {
		claimer := newMemoryFirstRoutedClaimer()
		fp := &fakeProvider{
			proxyErr: &providers.UpstreamErrorResponse{
				Status: http.StatusBadRequest,
				Body:   []byte(`{"type":"error","error":{"type":"invalid_request_error","message":"bad request"}}`),
			},
		}
		svc := newFirstRoutedTestService(providers.ProviderAnthropic, "claude-sonnet-4-6", fp, claimer)
		body := []byte(`{"model":"claude-sonnet-4-6","max_tokens":1024,"stream":false,"messages":[{"role":"user","content":"hi"}]}`)

		req1 := httptest.NewRequestWithContext(t.Context(), http.MethodPost, "/v1/messages", nil)
		rec1 := httptest.NewRecorder()
		_ = svc.ProxyMessages(firstRoutedCtx("key-retry"), body, rec1, req1)
		assert.Equal(t, http.StatusBadRequest, rec1.Code)
		assert.NotContains(t, rec1.Body.String(), confirmation)

		fp.proxyErr = nil
		fp.proxyResponse = func(w http.ResponseWriter) {
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write([]byte(`{"id":"msg_ok","type":"message","role":"assistant","model":"claude-sonnet-4-6","content":[{"type":"text","text":"Recovered!"}],"stop_reason":"end_turn","usage":{"input_tokens":5,"output_tokens":4}}`))
		}
		req2 := httptest.NewRequestWithContext(t.Context(), http.MethodPost, "/v1/messages", nil)
		rec2 := httptest.NewRecorder()
		require.NoError(t, svc.ProxyMessages(firstRoutedCtx("key-retry"), body, rec2, req2))
		text := gjson.GetBytes(rec2.Body.Bytes(), "content.0.text").String()
		assert.True(t, strings.HasPrefix(text, translate.FirstRoutedPromptPrefix), "got: %q", text)
		assert.True(t, strings.HasSuffix(text, translate.FirstRoutedPromptSuffix), "got: %q", text)
	})
}
