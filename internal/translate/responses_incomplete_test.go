package translate_test

import (
	"net/http"
	"net/http/httptest"
	"testing"

	"weave-os/router/internal/providers"
	"weave-os/router/internal/router"
	"weave-os/router/internal/translate"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/tidwall/gjson"
)

func TestResponsesWriter_LengthTruncatedNonStreamingReturnsIncomplete(t *testing.T) {
	cases := []struct {
		name              string
		body              string
		wantReasoningText string
		wantMessageText   string
	}{
		{
			name:              "reasoning_content exhausted max_output_tokens",
			body:              `{"id":"chatcmpl-1","object":"chat.completion","choices":[{"index":0,"message":{"role":"assistant","content":null,"reasoning_content":"Thinking through the answer..."},"finish_reason":"length"}],"usage":{"prompt_tokens":15,"completion_tokens":64,"total_tokens":79}}`,
			wantReasoningText: "Thinking through the answer...",
		},
		{
			name:              "reasoning field exhausted max_output_tokens",
			body:              `{"id":"chatcmpl-2","object":"chat.completion","choices":[{"index":0,"message":{"role":"assistant","content":"","reasoning":"Deliberating..."},"finish_reason":"length"}],"usage":{"prompt_tokens":15,"completion_tokens":64,"total_tokens":79}}`,
			wantReasoningText: "Deliberating...",
		},
		{
			name: "hidden reasoning with empty content exhausted max_output_tokens",
			body: `{"id":"chatcmpl-3","object":"chat.completion","choices":[{"index":0,"message":{"role":"assistant","content":null},"finish_reason":"length"}],"usage":{"prompt_tokens":15,"completion_tokens":64,"total_tokens":79}}`,
		},
		{
			name:            "partial visible text truncated by length",
			body:            `{"id":"chatcmpl-4","object":"chat.completion","choices":[{"index":0,"message":{"role":"assistant","content":"Partial answer"},"finish_reason":"length"}],"usage":{"prompt_tokens":15,"completion_tokens":64,"total_tokens":79}}`,
			wantMessageText: "Partial answer",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			rec := httptest.NewRecorder()
			w := translate.NewResponsesWriter(rec, "deepseek/deepseek-v4-pro")
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(http.StatusOK)

			_, err := w.Write([]byte(tc.body))
			require.NoError(t, err)
			require.NoError(t, w.Finalize())

			assert.Equal(t, http.StatusOK, rec.Code)
			resp := gjson.ParseBytes(rec.Body.Bytes())
			assert.Equal(t, "incomplete", resp.Get("status").String())
			assert.Equal(t, "max_output_tokens", resp.Get("incomplete_details.reason").String())
			assert.Equal(t, int64(15), resp.Get("usage.input_tokens").Int())
			assert.Equal(t, int64(64), resp.Get("usage.output_tokens").Int())

			if tc.wantReasoningText != "" {
				assert.Equal(t, "reasoning", resp.Get("output.0.type").String())
				assert.Equal(t, tc.wantReasoningText, resp.Get("output.0.summary.0.text").String())
			}
			if tc.wantMessageText != "" {
				assert.Equal(t, "message", resp.Get("output.0.type").String())
				assert.Equal(t, tc.wantMessageText, resp.Get("output.0.content.0.text").String())
			}
		})
	}
}

func TestResponsesWriter_LengthTruncatedStreamingReturnsIncomplete(t *testing.T) {
	cases := []struct {
		name              string
		chunks            []string
		wantReasoningText string
		wantMessageText   string
	}{
		{
			name: "reasoning_content with usage on finish chunk",
			chunks: []string{
				`data: {"choices":[{"index":0,"delta":{"reasoning_content":"Step 1. "},"finish_reason":null}]}` + "\n\n",
				`data: {"choices":[{"index":0,"delta":{"reasoning_content":"Step 2."},"finish_reason":null}]}` + "\n\n",
				`data: {"choices":[{"index":0,"delta":{},"finish_reason":"length"}],"usage":{"prompt_tokens":12,"completion_tokens":64,"total_tokens":76}}` + "\n\n",
				"data: [DONE]\n\n",
			},
			wantReasoningText: "Step 1. Step 2.",
		},
		{
			name: "reasoning field with trailing usage chunk",
			chunks: []string{
				`data: {"choices":[{"index":0,"delta":{"reasoning":"Deep thought"},"finish_reason":null}]}` + "\n\n",
				`data: {"choices":[{"index":0,"delta":{},"finish_reason":"length"}],"usage":null}` + "\n\n",
				`data: {"choices":[],"usage":{"prompt_tokens":12,"completion_tokens":64,"total_tokens":76}}` + "\n\n",
				"data: [DONE]\n\n",
			},
			wantReasoningText: "Deep thought",
		},
		{
			name: "hidden reasoning with empty deltas and finish_reason length",
			chunks: []string{
				`data: {"choices":[{"index":0,"delta":{},"finish_reason":"length"}],"usage":{"prompt_tokens":12,"completion_tokens":64,"total_tokens":76}}` + "\n\n",
				"data: [DONE]\n\n",
			},
		},
		{
			name: "hidden reasoning with trailing usage chunk",
			chunks: []string{
				`data: {"choices":[{"index":0,"delta":{},"finish_reason":"length"}],"usage":null}` + "\n\n",
				`data: {"choices":[],"usage":{"prompt_tokens":12,"completion_tokens":64,"total_tokens":76}}` + "\n\n",
				"data: [DONE]\n\n",
			},
		},
		{
			name: "partial visible text truncated at length",
			chunks: []string{
				`data: {"choices":[{"index":0,"delta":{"content":"Partial"},"finish_reason":null}]}` + "\n\n",
				`data: {"choices":[{"index":0,"delta":{},"finish_reason":"length"}],"usage":{"prompt_tokens":12,"completion_tokens":64,"total_tokens":76}}` + "\n\n",
				"data: [DONE]\n\n",
			},
			wantMessageText: "Partial",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			rec := httptest.NewRecorder()
			w := translate.NewResponsesWriter(rec, "deepseek/deepseek-v4-pro")
			require.NoError(t, w.Prelude(true))

			for _, chunk := range tc.chunks {
				_, err := w.Write([]byte(chunk))
				require.NoError(t, err)
			}
			require.NoError(t, w.Finalize())

			assert.Equal(t, http.StatusOK, rec.Code)
			events := parseSSEEvents(t, rec.Body.Bytes())
			require.NotEmpty(t, events)
			types := eventTypes(events)
			assert.Contains(t, types, "response.incomplete")
			assert.NotContains(t, types, "response.completed")
			assert.NotContains(t, types, "response.failed")

			final := events[len(events)-1]
			assert.Equal(t, "response.incomplete", final["type"])
			resp := mustAs[map[string]any](t, final["response"])
			assert.Equal(t, "incomplete", resp["status"])
			details := mustAs[map[string]any](t, resp["incomplete_details"])
			assert.Equal(t, "max_output_tokens", details["reason"])

			usage := mustAs[map[string]any](t, resp["usage"])
			assert.EqualValues(t, 12, usage["input_tokens"])
			assert.EqualValues(t, 64, usage["output_tokens"])

			output := mustAs[[]any](t, resp["output"])
			if tc.wantReasoningText != "" {
				require.NotEmpty(t, output)
				item := mustAs[map[string]any](t, output[0])
				assert.Equal(t, "reasoning", item["type"])
				summary := mustAs[[]any](t, item["summary"])
				require.Len(t, summary, 1)
				assert.Equal(t, tc.wantReasoningText, mustAs[map[string]any](t, summary[0])["text"])
			}
			if tc.wantMessageText != "" {
				require.NotEmpty(t, output)
				item := mustAs[map[string]any](t, output[0])
				assert.Equal(t, "message", item["type"])
				content := mustAs[[]any](t, item["content"])
				require.Len(t, content, 1)
				assert.Equal(t, tc.wantMessageText, mustAs[map[string]any](t, content[0])["text"])
			}
		})
	}
}

func TestResponsesWriter_EmptyNonLengthStillErrors(t *testing.T) {
	t.Run("non-streaming empty stop", func(t *testing.T) {
		rec := httptest.NewRecorder()
		w := translate.NewResponsesWriter(rec, "deepseek/deepseek-v4-pro")
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusOK)
		_, err := w.Write([]byte(`{"choices":[{"message":{"role":"assistant","content":null},"finish_reason":"stop"}]}`))
		require.NoError(t, err)
		require.ErrorIs(t, w.Finalize(), providers.ErrUpstreamEmptyCompletion)
	})

	t.Run("non-streaming reasoning-only stop", func(t *testing.T) {
		rec := httptest.NewRecorder()
		w := translate.NewResponsesWriter(rec, "deepseek/deepseek-v4-pro")
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusOK)
		_, err := w.Write([]byte(`{"choices":[{"message":{"role":"assistant","content":null,"reasoning_content":"only thoughts"},"finish_reason":"stop"}]}`))
		require.NoError(t, err)
		require.ErrorIs(t, w.Finalize(), providers.ErrUpstreamEmptyCompletion)
	})

	t.Run("streaming empty stop", func(t *testing.T) {
		rec := httptest.NewRecorder()
		w := translate.NewResponsesWriter(rec, "deepseek/deepseek-v4-pro")
		require.NoError(t, w.Prelude(true))
		_, err := w.Write([]byte(`data: {"choices":[{"index":0,"delta":{},"finish_reason":"stop"}]}` + "\n\n"))
		require.ErrorIs(t, err, providers.ErrUpstreamEmptyCompletion)
	})
}

func TestPrepareOpenAI_MaxCompletionTokensForNonReasoningChatUpstreams(t *testing.T) {
	reqBody := []byte(`{"model":"deepseek/deepseek-v4-pro","max_output_tokens":64,"input":"Reply with OK."}`)
	chatBody, _, _, err := translate.ResponsesToChatCompletions(reqBody)
	require.NoError(t, err)

	env, err := translate.ParseOpenAI(chatBody)
	require.NoError(t, err)

	for _, provider := range []string{providers.ProviderOpenRouter, providers.ProviderFireworks, providers.ProviderDeepInfra} {
		t.Run("non-reasoning "+provider+" rewrites to max_tokens", func(t *testing.T) {
			prep, err := env.PrepareOpenAI(http.Header{}, translate.EmitOptions{
				TargetModel:    "deepseek/deepseek-v4-pro",
				TargetProvider: provider,
				Capabilities:   router.Lookup("deepseek/deepseek-v4-pro"),
			})
			require.NoError(t, err)
			assert.Equal(t, int64(64), gjson.GetBytes(prep.Body, "max_tokens").Int())
			assert.False(t, gjson.GetBytes(prep.Body, "max_completion_tokens").Exists())
		})
	}

	t.Run("reasoning target keeps max_completion_tokens", func(t *testing.T) {
		prep, err := env.PrepareOpenAI(http.Header{}, translate.EmitOptions{
			TargetModel:    "minimax/minimax-m3.1-flash",
			TargetProvider: providers.ProviderFireworks,
			Capabilities:   router.Lookup("minimax/minimax-m3.1-flash"),
		})
		require.NoError(t, err)
		assert.Equal(t, int64(64), gjson.GetBytes(prep.Body, "max_completion_tokens").Int())
		assert.False(t, gjson.GetBytes(prep.Body, "max_tokens").Exists())
	})

	t.Run("openai non-reasoning target keeps max_completion_tokens", func(t *testing.T) {
		prep, err := env.PrepareOpenAI(http.Header{}, translate.EmitOptions{
			TargetModel:    "gpt-4o",
			TargetProvider: providers.ProviderOpenAI,
			Capabilities:   router.Lookup("gpt-4o"),
		})
		require.NoError(t, err)
		assert.Equal(t, int64(64), gjson.GetBytes(prep.Body, "max_completion_tokens").Int())
		assert.False(t, gjson.GetBytes(prep.Body, "max_tokens").Exists())
	})

	t.Run("null max_tokens with max_completion_tokens rewrites cleanly", func(t *testing.T) {
		nullEnv, err := translate.ParseOpenAI([]byte(`{"model":"deepseek/deepseek-v4-pro","messages":[{"role":"user","content":"hi"}],"max_tokens":null,"max_completion_tokens":256}`))
		require.NoError(t, err)
		prep, err := nullEnv.PrepareOpenAI(http.Header{}, translate.EmitOptions{
			TargetModel:    "deepseek/deepseek-v4-pro",
			TargetProvider: providers.ProviderOpenRouter,
			Capabilities:   router.Lookup("deepseek/deepseek-v4-pro"),
		})
		require.NoError(t, err)
		assert.Equal(t, gjson.Number, gjson.GetBytes(prep.Body, "max_tokens").Type)
		assert.Equal(t, int64(256), gjson.GetBytes(prep.Body, "max_tokens").Int())
		assert.False(t, gjson.GetBytes(prep.Body, "max_completion_tokens").Exists())
	})

	t.Run("both numeric uses stricter cap when max_completion_tokens is greater", func(t *testing.T) {
		bothEnv, err := translate.ParseOpenAI([]byte(`{"model":"deepseek/deepseek-v4-pro","messages":[{"role":"user","content":"hi"}],"max_tokens":128,"max_completion_tokens":256}`))
		require.NoError(t, err)
		prep, err := bothEnv.PrepareOpenAI(http.Header{}, translate.EmitOptions{
			TargetModel:    "deepseek/deepseek-v4-pro",
			TargetProvider: providers.ProviderOpenRouter,
			Capabilities:   router.Lookup("deepseek/deepseek-v4-pro"),
		})
		require.NoError(t, err)
		assert.Equal(t, int64(128), gjson.GetBytes(prep.Body, "max_tokens").Int())
		assert.False(t, gjson.GetBytes(prep.Body, "max_completion_tokens").Exists())
	})

	t.Run("both numeric uses stricter cap when max_completion_tokens is smaller", func(t *testing.T) {
		bothEnv, err := translate.ParseOpenAI([]byte(`{"model":"deepseek/deepseek-v4-pro","messages":[{"role":"user","content":"hi"}],"max_tokens":512,"max_completion_tokens":128}`))
		require.NoError(t, err)
		prep, err := bothEnv.PrepareOpenAI(http.Header{}, translate.EmitOptions{
			TargetModel:    "deepseek/deepseek-v4-pro",
			TargetProvider: providers.ProviderOpenRouter,
			Capabilities:   router.Lookup("deepseek/deepseek-v4-pro"),
		})
		require.NoError(t, err)
		assert.Equal(t, int64(128), gjson.GetBytes(prep.Body, "max_tokens").Int())
		assert.False(t, gjson.GetBytes(prep.Body, "max_completion_tokens").Exists())
	})
}

func TestResponsesWriter_LengthTruncatedNonStreamingBadgeConsistent(t *testing.T) {
	const badge = "Routed to deepseek/deepseek-v4-pro\n\n"
	const footer = "\n\n_Weave Router feedback:_ `$rf +` good"

	t.Run("reasoning-only length keeps badge and omits footer", func(t *testing.T) {
		rec := httptest.NewRecorder()
		w := translate.NewResponsesWriter(rec, "deepseek/deepseek-v4-pro")
		w.SetBadgeText(badge)
		w.SetFooterText(footer)
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusOK)

		_, err := w.Write([]byte(`{"id":"chatcmpl-1","object":"chat.completion","choices":[{"index":0,"message":{"role":"assistant","content":null,"reasoning_content":"Thinking..."},"finish_reason":"length"}],"usage":{"prompt_tokens":15,"completion_tokens":64,"total_tokens":79}}`))
		require.NoError(t, err)
		require.NoError(t, w.Finalize())

		resp := gjson.ParseBytes(rec.Body.Bytes())
		assert.Equal(t, "incomplete", resp.Get("status").String())
		assert.Equal(t, "max_output_tokens", resp.Get("incomplete_details.reason").String())
		output := resp.Get("output").Array()
		require.Len(t, output, 2)
		assert.Equal(t, "reasoning", output[0].Get("type").String())
		assert.Equal(t, "message", output[1].Get("type").String())
		assert.Equal(t, badge, output[1].Get("content.0.text").String())
		assert.NotContains(t, rec.Body.String(), "Weave Router feedback")
	})

	t.Run("hidden reasoning length keeps badge and omits footer", func(t *testing.T) {
		rec := httptest.NewRecorder()
		w := translate.NewResponsesWriter(rec, "deepseek/deepseek-v4-pro")
		w.SetBadgeText(badge)
		w.SetFooterText(footer)
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusOK)

		_, err := w.Write([]byte(`{"id":"chatcmpl-2","object":"chat.completion","choices":[{"index":0,"message":{"role":"assistant","content":null},"finish_reason":"length"}],"usage":{"prompt_tokens":15,"completion_tokens":64,"total_tokens":79}}`))
		require.NoError(t, err)
		require.NoError(t, w.Finalize())

		resp := gjson.ParseBytes(rec.Body.Bytes())
		assert.Equal(t, "incomplete", resp.Get("status").String())
		output := resp.Get("output").Array()
		require.Len(t, output, 1)
		assert.Equal(t, "message", output[0].Get("type").String())
		assert.Equal(t, badge, output[0].Get("content.0.text").String())
		assert.NotContains(t, rec.Body.String(), "Weave Router feedback")
	})

	t.Run("partial text length keeps badge without footer", func(t *testing.T) {
		rec := httptest.NewRecorder()
		w := translate.NewResponsesWriter(rec, "deepseek/deepseek-v4-pro")
		w.SetBadgeText(badge)
		w.SetFooterText(footer)
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusOK)

		_, err := w.Write([]byte(`{"id":"chatcmpl-3","object":"chat.completion","choices":[{"index":0,"message":{"role":"assistant","content":"Partial answer"},"finish_reason":"length"}],"usage":{"prompt_tokens":15,"completion_tokens":64,"total_tokens":79}}`))
		require.NoError(t, err)
		require.NoError(t, w.Finalize())

		resp := gjson.ParseBytes(rec.Body.Bytes())
		assert.Equal(t, "incomplete", resp.Get("status").String())
		output := resp.Get("output").Array()
		require.Len(t, output, 1)
		assert.Equal(t, "message", output[0].Get("type").String())
		assert.Equal(t, badge+"Partial answer", output[0].Get("content.0.text").String())
		assert.NotContains(t, rec.Body.String(), "Weave Router feedback")
	})
}

func TestResponsesWriter_LengthTruncatedStreamingBadgeConsistent(t *testing.T) {
	const badge = "Routed to deepseek/deepseek-v4-pro\n\n"
	const footer = "\n\n_Weave Router feedback:_ `$rf +` good"

	for _, withPrelude := range []bool{true, false} {
		mode := "without_prelude"
		if withPrelude {
			mode = "with_prelude"
		}
		t.Run("reasoning-only length "+mode, func(t *testing.T) {
			rec := httptest.NewRecorder()
			w := translate.NewResponsesWriter(rec, "deepseek/deepseek-v4-pro")
			w.SetBadgeText(badge)
			w.SetFooterText(footer)
			if withPrelude {
				require.NoError(t, w.Prelude(true))
			} else {
				w.Header().Set("Content-Type", "text/event-stream")
				w.WriteHeader(http.StatusOK)
			}

			for _, chunk := range []string{
				`data: {"choices":[{"index":0,"delta":{"reasoning_content":"Step 1."},"finish_reason":null}]}` + "\n\n",
				`data: {"choices":[{"index":0,"delta":{},"finish_reason":"length"}],"usage":{"prompt_tokens":12,"completion_tokens":64,"total_tokens":76}}` + "\n\n",
				"data: [DONE]\n\n",
			} {
				_, err := w.Write([]byte(chunk))
				require.NoError(t, err)
			}
			require.NoError(t, w.Finalize())

			assert.NotContains(t, rec.Body.String(), "Weave Router feedback")
			events := parseSSEEvents(t, rec.Body.Bytes())
			final := events[len(events)-1]
			assert.Equal(t, "response.incomplete", final["type"])
			resp := mustAs[map[string]any](t, final["response"])
			output := mustAs[[]any](t, resp["output"])
			require.Len(t, output, 2)
			var sawReasoning, sawBadgeMessage bool
			for _, raw := range output {
				item := mustAs[map[string]any](t, raw)
				switch item["type"] {
				case "reasoning":
					sawReasoning = true
				case "message":
					content := mustAs[[]any](t, item["content"])
					require.Len(t, content, 1)
					assert.Equal(t, badge, mustAs[map[string]any](t, content[0])["text"])
					sawBadgeMessage = true
				}
			}
			assert.True(t, sawReasoning)
			assert.True(t, sawBadgeMessage)
		})

		t.Run("empty length "+mode, func(t *testing.T) {
			rec := httptest.NewRecorder()
			w := translate.NewResponsesWriter(rec, "deepseek/deepseek-v4-pro")
			w.SetBadgeText(badge)
			w.SetFooterText(footer)
			if withPrelude {
				require.NoError(t, w.Prelude(true))
			} else {
				w.Header().Set("Content-Type", "text/event-stream")
				w.WriteHeader(http.StatusOK)
			}

			for _, chunk := range []string{
				`data: {"choices":[{"index":0,"delta":{},"finish_reason":"length"}],"usage":{"prompt_tokens":12,"completion_tokens":64,"total_tokens":76}}` + "\n\n",
				"data: [DONE]\n\n",
			} {
				_, err := w.Write([]byte(chunk))
				require.NoError(t, err)
			}
			require.NoError(t, w.Finalize())

			assert.NotContains(t, rec.Body.String(), "Weave Router feedback")
			events := parseSSEEvents(t, rec.Body.Bytes())
			final := events[len(events)-1]
			assert.Equal(t, "response.incomplete", final["type"])
			resp := mustAs[map[string]any](t, final["response"])
			output := mustAs[[]any](t, resp["output"])
			require.Len(t, output, 1)
			msg := mustAs[map[string]any](t, output[0])
			assert.Equal(t, "message", msg["type"])
			content := mustAs[[]any](t, msg["content"])
			require.Len(t, content, 1)
			assert.Equal(t, badge, mustAs[map[string]any](t, content[0])["text"])
		})
	}
}
