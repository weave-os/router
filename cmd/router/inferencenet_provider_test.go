package main

import (
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"weave-os/router/internal/providers"
	"weave-os/router/internal/router"
)

func TestInferenceNetProvider(t *testing.T) {
	const model = "moonshotai/kimi-k3.1"
	const upstreamModel = "moonshotai/kimi-k3.1-pro"

	for _, tc := range []struct {
		name        string
		method      string
		path        string
		contentType string
		response    string
		stream      bool
		status      int
	}{
		{"models", http.MethodGet, "/v1/models", "application/json", `{"data":[{"id":"moonshotai/kimi-k3.1-pro"}]}`, false, http.StatusOK},
		{"chat", http.MethodPost, "/v1/chat/completions", "application/json", `{"choices":[{"message":{"content":"hello"}}]}`, false, http.StatusOK},
		{"stream", http.MethodPost, "/v1/chat/completions", "text/event-stream", "data: {\"choices\":[{\"delta\":{\"content\":\"hello\"}}]}\n\ndata: [DONE]\n\n", true, http.StatusOK},
		{"unauthorized", http.MethodPost, "/v1/chat/completions", "application/json", `{"error":{"message":"invalid credential"}}`, false, http.StatusUnauthorized},
	} {
		t.Run(tc.name, func(t *testing.T) {
			upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				assert.Equal(t, tc.method, r.Method)
				assert.Equal(t, tc.path, r.URL.Path)
				assert.Equal(t, "Bearer test-key", r.Header.Get("Authorization"))
				if tc.method == http.MethodPost {
					var body struct {
						Model  string `json:"model"`
						Stream bool   `json:"stream"`
					}
					assert.NoError(t, json.NewDecoder(r.Body).Decode(&body))
					assert.Equal(t, upstreamModel, body.Model)
					assert.Equal(t, tc.stream, body.Stream)
				}
				w.Header().Set("Content-Type", tc.contentType)
				w.WriteHeader(tc.status)
				_, _ = io.WriteString(w, tc.response)
			}))
			defer upstream.Close()

			t.Setenv("INFERENCE_API_KEY", "test-key")
			t.Setenv("INFERENCE_BASE_URL", upstream.URL+"/v1/")
			clients := make(map[string]providers.Client)
			keyed := make(map[string]struct{})
			registerInferenceNetProvider(clients, keyed, slog.New(slog.DiscardHandler), false, upstream.Client())
			require.Contains(t, keyed, providers.ProviderInferenceNet)
			client := clients[providers.ProviderInferenceNet]

			if tc.method == http.MethodGet {
				lister, ok := client.(providers.ModelLister)
				require.True(t, ok)
				ids, err := lister.ListModels(t.Context())
				require.NoError(t, err)
				assert.Equal(t, []string{upstreamModel}, ids)
				return
			}

			body, err := json.Marshal(map[string]any{
				"model": model, "stream": tc.stream,
				"messages": []map[string]string{{"role": "user", "content": "hello"}},
			})
			require.NoError(t, err)
			recorder := httptest.NewRecorder()
			request := httptest.NewRequestWithContext(t.Context(), http.MethodPost, "/v1/chat/completions", nil)
			err = client.Proxy(t.Context(), router.Decision{Model: model}, providers.PreparedRequest{Body: body}, recorder, request)
			if tc.status == http.StatusUnauthorized {
				var upstreamErr *providers.UpstreamErrorResponse
				require.ErrorAs(t, err, &upstreamErr)
				assert.Equal(t, http.StatusUnauthorized, upstreamErr.Status)
				assert.Contains(t, string(upstreamErr.Body), "invalid credential")
				return
			}
			require.NoError(t, err)
			assert.Equal(t, http.StatusOK, recorder.Code)
			assert.Equal(t, tc.contentType, recorder.Header().Get("Content-Type"))
			assert.Equal(t, tc.response, recorder.Body.String())
		})
	}
}
