package proxy_test

import (
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"weave-os/router/internal/providers"
	"weave-os/router/internal/router"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/tidwall/gjson"
)

func TestProxyMessagesDisablesDeepSeekThinkingOnMakora(t *testing.T) {
	const model = "deepseek/deepseek-v4.1-flash"
	upstream := &fakeProvider{proxyResponse: func(writer http.ResponseWriter) {
		writer.Header().Set("Content-Type", "application/json")
		writer.WriteHeader(http.StatusOK)
		_, _ = io.WriteString(writer, `{"id":"chatcmpl-test","object":"chat.completion","choices":[{"message":{"role":"assistant","content":"ok"},"finish_reason":"stop"}]}`)
	}}
	service := makeProxyService(router.Decision{Provider: providers.ProviderMakora, Model: model, Reason: "test"},
		map[string]providers.Client{providers.ProviderMakora: upstream})
	body := `{"model":"claude-opus-4-7","max_tokens":64,"tools":[{"name":"lookup","input_schema":{"type":"object"}}],"messages":[{"role":"user","content":"Say hi."}]}`
	recorder := httptest.NewRecorder()
	request := httptest.NewRequestWithContext(t.Context(), http.MethodPost, "/v1/messages", strings.NewReader(body))
	require.NoError(t, service.ProxyMessages(t.Context(), []byte(body), recorder, request))
	require.Len(t, upstream.proxyBodies, 1)
	require.Equal(t, []providers.Endpoint{providers.EndpointChatCompletions}, upstream.proxyEndpoints)
	assert.Equal(t, model, gjson.GetBytes(upstream.proxyBodies[0], "model").String())
	assert.Equal(t, "false", gjson.GetBytes(upstream.proxyBodies[0], "chat_template_kwargs.thinking").Raw)
}
