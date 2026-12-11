package openaicompat_test

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/tidwall/gjson"

	"weave-os/router/internal/providers"
	"weave-os/router/internal/providers/openaicompat"
	"weave-os/router/internal/router"
)

type modelCanonicalizationCase struct {
	name             string
	catalogModel     string
	endpoint         providers.Endpoint
	contentType      string
	upstreamStatus   int
	upstreamChunks   []string
	wantRequestModel string
	wantNoContentLen bool
	assertBody       func(t *testing.T, body string)
}

func modelCanonicalizationCases() []modelCanonicalizationCase {
	return []modelCanonicalizationCase{
		{
			name:             "non-stream JSON rewrites provider wire model back to canonical catalog ID",
			catalogModel:     "minimax/minimax-m3.1-flash",
			endpoint:         providers.EndpointChatCompletions,
			contentType:      "application/json",
			upstreamStatus:   http.StatusOK,
			wantRequestModel: "accounts/fireworks/models/minimax-m3p1-flash",
			wantNoContentLen: true,
			upstreamChunks: []string{
				`{"id":"chatcmpl-1","object":"chat.completion","model":"accounts/fireworks/models/minimax-m3p1-flash","choices":[{"index":0,"message":{"role":"assistant","content":"OK"},"finish_reason":"stop"}],"usage":{"prompt_tokens":10,"completion_tokens":2,"total_tokens":12}}`,
			},
			assertBody: func(t *testing.T, body string) {
				t.Helper()
				require.True(t, json.Valid([]byte(body)), "body=%s", body)
				assert.Equal(t, "minimax/minimax-m3.1-flash", gjson.Get(body, "model").String())
				assert.Equal(t, "OK", gjson.Get(body, "choices.0.message.content").String())
				assert.Equal(t, int64(12), gjson.Get(body, "usage.total_tokens").Int())
			},
		},
		{
			name:             "SSE stream rewrites model on every JSON chunk while preserving keepalives and DONE",
			catalogModel:     "deepseek/deepseek-v4.1-flash",
			endpoint:         providers.EndpointChatCompletions,
			contentType:      "text/event-stream",
			upstreamStatus:   http.StatusOK,
			wantRequestModel: "deepseek-ai/DeepSeek-V4.1-Flash",
			upstreamChunks: []string{
				": OPENROUTER PROCESSING\n\n",
				`data: {"id":"chatcmpl-2","object":"chat.completion.chunk","model":"deepseek-ai/DeepSeek-V4.1-Flash","choices":[{"index":0,"delta":{"content":"Hi"},"finish_reason":null}]}`,
				"\n\n",
				`data: {"id":"chatcmpl-2","object":"chat.completion.chunk","model":"deepseek-ai/DeepSeek-V4.1-Flash","choices":[{"index":0,"delta":{},"finish_reason":"stop"}]}`,
				"\n\ndata: [DONE]\n\n",
			},
			assertBody: func(t *testing.T, body string) {
				t.Helper()
				assert.Contains(t, body, ": OPENROUTER PROCESSING\n\n")
				assert.Contains(t, body, "data: [DONE]\n\n")
				assert.NotContains(t, body, "deepseek-ai/DeepSeek-V4.1-Flash")
				chunks := extractSSEDataJSON(body)
				require.Len(t, chunks, 2)
				for _, chunk := range chunks {
					assert.Equal(t, "deepseek/deepseek-v4.1-flash", gjson.Get(chunk, "model").String())
				}
			},
		},
		{
			name:             "unmapped model leaves upstream response model untouched",
			catalogModel:     "qwen/qwen3-coder",
			endpoint:         providers.EndpointChatCompletions,
			contentType:      "application/json",
			upstreamStatus:   http.StatusOK,
			wantRequestModel: "qwen/qwen3-coder",
			upstreamChunks: []string{
				`{"id":"chatcmpl-3","object":"chat.completion","model":"qwen/qwen3-coder-snapshot"}`,
			},
			assertBody: func(t *testing.T, body string) {
				t.Helper()
				assert.Equal(t, "qwen/qwen3-coder-snapshot", gjson.Get(body, "model").String())
			},
		},
		{
			name:             "mapped model does not inject model field when upstream omits it",
			catalogModel:     "minimax/minimax-m3.1-flash",
			endpoint:         providers.EndpointChatCompletions,
			contentType:      "application/json",
			upstreamStatus:   http.StatusOK,
			wantRequestModel: "accounts/fireworks/models/minimax-m3p1-flash",
			upstreamChunks: []string{
				`{"id":"chatcmpl-4","object":"chat.completion"}`,
			},
			assertBody: func(t *testing.T, body string) {
				t.Helper()
				assert.False(t, gjson.Get(body, "model").Exists())
			},
		},
		{
			name:             "responses endpoint is not rewritten",
			catalogModel:     "minimax/minimax-m3.1-flash",
			endpoint:         providers.EndpointResponses,
			contentType:      "application/json",
			upstreamStatus:   http.StatusOK,
			wantRequestModel: "accounts/fireworks/models/minimax-m3p1-flash",
			upstreamChunks: []string{
				`{"id":"resp-1","object":"response","model":"accounts/fireworks/models/minimax-m3p1-flash"}`,
			},
			assertBody: func(t *testing.T, body string) {
				t.Helper()
				assert.Equal(t, "accounts/fireworks/models/minimax-m3p1-flash", gjson.Get(body, "model").String())
			},
		},
	}
}

func TestProxy_CanonicalizesMappedModelInChatResponses(t *testing.T) {
	idMap := map[string]string{
		"minimax/minimax-m3.1-flash":   "accounts/fireworks/models/minimax-m3p1-flash",
		"deepseek/deepseek-v4.1-flash": "deepseek-ai/DeepSeek-V4.1-Flash",
	}

	for _, tc := range modelCanonicalizationCases() {
		t.Run(tc.name, func(t *testing.T) {
			var gotReqModel string
			isSSE := strings.Contains(tc.contentType, "text/event-stream")
			joined := strings.Join(tc.upstreamChunks, "")
			upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				raw, _ := io.ReadAll(r.Body)
				gotReqModel = gjson.GetBytes(raw, "model").String()
				w.Header().Set("Content-Type", tc.contentType)
				if !isSSE {
					w.Header().Set("Content-Length", strconv.Itoa(len(joined)))
				}
				w.WriteHeader(tc.upstreamStatus)
				flusher, _ := w.(http.Flusher)
				for _, chunk := range tc.upstreamChunks {
					_, _ = io.WriteString(w, chunk)
					if isSSE && flusher != nil {
						flusher.Flush()
					}
				}
			}))
			defer upstream.Close()

			c := openaicompat.NewClientWithModelIDMap("test-key", upstream.URL, idMap)
			rec := httptest.NewRecorder()
			req := httptest.NewRequestWithContext(t.Context(), http.MethodPost, "/v1/chat/completions", nil)
			prep := providers.PreparedRequest{
				Body:     []byte(`{"model":"` + tc.catalogModel + `","messages":[{"role":"user","content":"hi"}]}`),
				Headers:  make(http.Header),
				Endpoint: tc.endpoint,
			}
			err := c.Proxy(context.Background(), router.Decision{Provider: providers.ProviderFireworks, Model: tc.catalogModel}, prep, rec, req)
			require.NoError(t, err)
			assert.Equal(t, tc.wantRequestModel, gotReqModel)
			assert.Equal(t, tc.upstreamStatus, rec.Code)
			if tc.wantNoContentLen {
				assert.Empty(t, rec.Header().Get("Content-Length"))
			}
			tc.assertBody(t, rec.Body.String())
		})
	}
}

func TestProxy_StripsOpenRouterUsageCost(t *testing.T) {
	cases := []struct {
		name           string
		provider       string
		modelIDMap     map[string]string
		catalogModel   string
		contentType    string
		upstreamChunks []string
		wantCostAbsent bool
		wantModel      string
	}{
		{
			name:         "openrouter non-stream strips usage.cost and usage.cost_details while preserving tokens",
			provider:     providers.ProviderOpenRouter,
			catalogModel: "deepseek/deepseek-v4-pro",
			contentType:  "application/json",
			upstreamChunks: []string{
				`{"id":"gen-1","object":"chat.completion","model":"deepseek/deepseek-v4-pro","choices":[{"index":0,"message":{"role":"assistant","content":"OK"},"finish_reason":"stop"}],"usage":{"prompt_tokens":18,"completion_tokens":7,"total_tokens":25,"prompt_tokens_details":{"cached_tokens":4},"completion_tokens_details":{"reasoning_tokens":3},"cost":0.0000495,"cost_details":{"upstream_inference_cost":0.0000495,"upstream_inference_prompt_cost":0.00001,"upstream_inference_completions_cost":0.0000395}}}`,
			},
			wantCostAbsent: true,
			wantModel:      "deepseek/deepseek-v4-pro",
		},
		{
			name:         "openrouter SSE strips usage.cost and usage.cost_details on trailing usage chunk",
			provider:     providers.ProviderOpenRouter,
			catalogModel: "deepseek/deepseek-v4-pro",
			contentType:  "text/event-stream",
			upstreamChunks: []string{
				`data: {"id":"gen-2","object":"chat.completion.chunk","model":"deepseek/deepseek-v4-pro","choices":[{"index":0,"delta":{"content":"OK"},"finish_reason":null}]}` + "\n\n",
				`data: {"id":"gen-2","object":"chat.completion.chunk","model":"deepseek/deepseek-v4-pro","choices":[{"index":0,"delta":{},"finish_reason":"stop"}],"usage":{"prompt_tokens":18,"completion_tokens":7,"total_tokens":25,"cost":0.0000495,"cost_details":{"upstream_inference_cost":0.0000495}}}` + "\n\n",
				"data: [DONE]\n\n",
			},
			wantCostAbsent: true,
			wantModel:      "deepseek/deepseek-v4-pro",
		},
		{
			name:         "openrouter with modelIDMap canonicalizes model and strips usage.cost together",
			provider:     providers.ProviderOpenRouter,
			modelIDMap:   map[string]string{"moonshotai/kimi-k3.1": "moonshotai/kimi-k3.1-pro"},
			catalogModel: "moonshotai/kimi-k3.1",
			contentType:  "application/json",
			upstreamChunks: []string{
				`{"id":"gen-3","object":"chat.completion","model":"moonshotai/kimi-k3.1-pro","choices":[{"index":0,"message":{"role":"assistant","content":"OK"},"finish_reason":"stop"}],"usage":{"prompt_tokens":10,"completion_tokens":5,"total_tokens":15,"cost":0.0001,"cost_details":{"upstream_inference_cost":0.0001}}}`,
			},
			wantCostAbsent: true,
			wantModel:      "moonshotai/kimi-k3.1",
		},
		{
			name:         "non-openrouter provider preserves response usage fields as-is",
			provider:     providers.ProviderFireworks,
			catalogModel: "deepseek/deepseek-v4-pro",
			contentType:  "application/json",
			upstreamChunks: []string{
				`{"id":"fw-1","object":"chat.completion","model":"deepseek/deepseek-v4-pro","choices":[{"index":0,"message":{"role":"assistant","content":"OK"},"finish_reason":"stop"}],"usage":{"prompt_tokens":18,"completion_tokens":7,"total_tokens":25,"cost":0.0000495,"cost_details":{"upstream_inference_cost":0.0000495}}}`,
			},
			wantCostAbsent: false,
			wantModel:      "deepseek/deepseek-v4-pro",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
				w.Header().Set("Content-Type", tc.contentType)
				w.WriteHeader(http.StatusOK)
				for _, chunk := range tc.upstreamChunks {
					_, _ = io.WriteString(w, chunk)
				}
			}))
			defer upstream.Close()

			c := openaicompat.NewClientWithModelIDMap("test-key", upstream.URL, tc.modelIDMap)
			rec := httptest.NewRecorder()
			req := httptest.NewRequestWithContext(t.Context(), http.MethodPost, "/v1/chat/completions", nil)
			prep := providers.PreparedRequest{
				Body:     []byte(`{"model":"` + tc.catalogModel + `","messages":[{"role":"user","content":"hi"}]}`),
				Headers:  make(http.Header),
				Endpoint: providers.EndpointChatCompletions,
			}
			err := c.Proxy(context.Background(), router.Decision{Provider: tc.provider, Model: tc.catalogModel}, prep, rec, req)
			require.NoError(t, err)

			var usagePayload string
			if strings.Contains(tc.contentType, "text/event-stream") {
				chunks := extractSSEDataJSON(rec.Body.String())
				require.Len(t, chunks, 2)
				usagePayload = chunks[1]
				assert.Contains(t, rec.Body.String(), "data: [DONE]\n\n")
			} else {
				usagePayload = rec.Body.String()
				require.True(t, json.Valid([]byte(usagePayload)), "body=%s", usagePayload)
			}

			assert.Equal(t, tc.wantModel, gjson.Get(usagePayload, "model").String())
			assert.Equal(t, tc.wantCostAbsent, !gjson.Get(usagePayload, "usage.cost").Exists())
			assert.Equal(t, tc.wantCostAbsent, !gjson.Get(usagePayload, "usage.cost_details").Exists())
			assert.Greater(t, gjson.Get(usagePayload, "usage.prompt_tokens").Int(), int64(0))
			assert.Greater(t, gjson.Get(usagePayload, "usage.completion_tokens").Int(), int64(0))
			assert.Greater(t, gjson.Get(usagePayload, "usage.total_tokens").Int(), int64(0))
		})
	}
}

func extractSSEDataJSON(body string) []string {
	var out []string
	for _, block := range strings.Split(body, "\n\n") {
		for _, line := range strings.Split(block, "\n") {
			line = strings.TrimSpace(line)
			if !strings.HasPrefix(line, "data:") {
				continue
			}
			payload := strings.TrimSpace(strings.TrimPrefix(line, "data:"))
			if payload == "" || payload == "[DONE]" {
				continue
			}
			out = append(out, payload)
		}
	}
	return out
}
