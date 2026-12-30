package openai_test

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"weave-os/router/internal/api/openai"
	"weave-os/router/internal/dispatch"
	"weave-os/router/internal/ingress"
	"weave-os/router/internal/providers"
	"weave-os/router/internal/proxy"
	"weave-os/router/internal/router"
	"weave-os/router/internal/router/hmm"

	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/tidwall/gjson"
)

type overflowRouter struct{}

func (overflowRouter) Route(context.Context, router.Request) (router.Decision, error) {
	return router.Decision{Provider: providers.ProviderOpenAI, Model: "gpt-5-mini", Reason: "test"}, nil
}

type overflowProvider struct{}

func (overflowProvider) Proxy(_ context.Context, _ router.Decision, _ providers.PreparedRequest, w http.ResponseWriter, _ *http.Request) error {
	w.Header().Set("Content-Type", "text/event-stream")
	w.WriteHeader(http.StatusOK)
	_, err := w.Write([]byte(`event: response.created
data: {"type":"response.created","response":{"id":"resp_1","status":"in_progress","output":[]}}

event: error
data: {"type":"error","error":{"type":"invalid_request_error","code":"context_length_exceeded","message":"Your input exceeds the context window of this model."}}

event: response.failed
data: {"type":"response.failed","response":{"id":"resp_1","status":"failed","error":{"code":"context_length_exceeded","message":"Your input exceeds the context window of this model."},"output":[]}}

`))
	if flusher, ok := w.(http.Flusher); ok {
		flusher.Flush()
	}
	return err
}

func (overflowProvider) Passthrough(context.Context, providers.PreparedRequest, http.ResponseWriter, *http.Request) error {
	return providers.ErrNotImplemented
}

func TestChatCompletionHandler_CrossFormatOverflowReturnsNativeError(t *testing.T) {
	gin.SetMode(gin.TestMode)
	for _, stream := range []bool{false, true} {
		t.Run(fmt.Sprintf("stream=%t", stream), func(t *testing.T) {
			svc := proxy.WithStrategyPorts(proxy.NewService(
				overflowRouter{}, dispatch.NewClients(map[string]providers.Client{providers.ProviderOpenAI: overflowProvider{}}),
				nil, nil, false, providers.ProviderOpenAI, "gpt-5-mini", nil), hmm.ServingPorts())

			engine := gin.New()
			engine.POST("/v1/chat/completions", openai.ChatCompletionHandler(svc, nil, ingress.ErrorVocabulary{Classify: proxy.ClassifyDispatchError, TerminalMessage: proxy.TerminalErrorMessage}))
			body := fmt.Sprintf(`{"model":"gpt-5-mini","max_tokens":1024,"stream":%t,"messages":[{"role":"user","content":"hi"}]}`, stream)
			rec := httptest.NewRecorder()
			req := httptest.NewRequestWithContext(t.Context(), http.MethodPost, "/v1/chat/completions", strings.NewReader(body))
			req.Header.Set("User-Agent", "codex_cli_rs/0.1.0")
			engine.ServeHTTP(rec, req)

			if stream {
				require.Equal(t, http.StatusOK, rec.Code)
				assert.Contains(t, rec.Body.String(), `"code":"context_length_exceeded"`)
				assert.Contains(t, rec.Body.String(), `"type":"invalid_request_error"`)
				assert.Contains(t, rec.Body.String(), "prompt is too long")
			} else {
				require.Equal(t, http.StatusBadRequest, rec.Code)
				assert.Equal(t, "context_length_exceeded", gjson.GetBytes(rec.Body.Bytes(), "error.code").String())
				assert.Equal(t, "invalid_request_error", gjson.GetBytes(rec.Body.Bytes(), "error.type").String())
				assert.Contains(t, gjson.GetBytes(rec.Body.Bytes(), "error.message").String(), "context window")
			}
			assert.NotContains(t, rec.Body.String(), "upstream Responses request failed")
		})
	}
}

type failIfCalledProvider struct {
	t *testing.T
}

func (p failIfCalledProvider) Proxy(_ context.Context, _ router.Decision, _ providers.PreparedRequest, _ http.ResponseWriter, _ *http.Request) error {
	p.t.Error("upstream provider must not be called")
	return nil
}

func (p failIfCalledProvider) Passthrough(context.Context, providers.PreparedRequest, http.ResponseWriter, *http.Request) error {
	p.t.Error("upstream provider must not be called")
	return nil
}

func TestOpenAIHandlers_DeepNestingAndDuplicateKeysReturn400(t *testing.T) {
	gin.SetMode(gin.TestMode)
	svc := proxy.WithStrategyPorts(proxy.NewService(
		overflowRouter{}, dispatch.NewClients(map[string]providers.Client{providers.ProviderOpenAI: failIfCalledProvider{t: t}}),
		nil, nil, false, providers.ProviderOpenAI, "gpt-5-mini", nil), hmm.ServingPorts())

	vocab := ingress.ErrorVocabulary{Classify: proxy.ClassifyDispatchError, TerminalMessage: proxy.TerminalErrorMessage}
	engine := gin.New()
	engine.POST("/v1/chat/completions", openai.ChatCompletionHandler(svc, nil, vocab))
	engine.POST("/v1/responses", openai.ResponsesHandler(svc, nil, vocab))

	deepBody := `{"model":"gpt-5-mini","a":` + strings.Repeat("[", 300) + `1` + strings.Repeat("]", 300) + `}`
	cases := map[string]string{
		"deep nesting":            deepBody,
		"plain duplicate model":   `{"model":"gpt-5-mini","model":"gpt-5.4","messages":[{"role":"user","content":"hi"}]}`,
		"escaped duplicate model": `{"model":"gpt-5-mini","\u006dodel":"gpt-5.4","messages":[{"role":"user","content":"hi"}]}`,
	}
	for _, path := range []string{"/v1/chat/completions", "/v1/responses"} {
		for name, body := range cases {
			t.Run(path+"/"+name, func(t *testing.T) {
				rec := httptest.NewRecorder()
				req := httptest.NewRequestWithContext(t.Context(), http.MethodPost, path, strings.NewReader(body))
				engine.ServeHTTP(rec, req)
				require.Equal(t, http.StatusBadRequest, rec.Code)
			})
		}
	}
}
