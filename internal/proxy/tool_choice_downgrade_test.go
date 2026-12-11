package proxy_test

import (
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"testing"

	"weave-os/router/internal/providers"
	"weave-os/router/internal/router"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/tidwall/gjson"
)

func TestProxyMessages_NamedToolChoiceDowngradeResponseHeader(t *testing.T) {
	const model = "claude-opus-5-5"
	provider := &fakeProvider{proxyResponse: func(w http.ResponseWriter) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = io.WriteString(w, `{"type":"message","role":"assistant","content":[{"type":"tool_use","id":"toolu_1","name":"ping","input":{}}],"stop_reason":"tool_use","usage":{"input_tokens":12,"output_tokens":3}}`)
	}}
	svc := makeProxyService(
		router.Decision{Provider: providers.ProviderAnthropic, Model: model},
		map[string]providers.Client{providers.ProviderAnthropic: provider},
	)
	body := []byte(fmt.Sprintf(`{
		"model":%q,
		"max_tokens":1024,
		"messages":[{"role":"user","content":"Check availability."}],
		"tools":[{"name":"ping","input_schema":{"type":"object"}}],
		"tool_choice":{"type":"tool","name":"ping"}
	}`, model))

	rec := httptest.NewRecorder()
	req := httptest.NewRequestWithContext(t.Context(), http.MethodPost, "/v1/messages", nil)
	require.NoError(t, svc.ProxyMessages(req.Context(), body, rec, req))
	require.Len(t, provider.proxyBodies, 1)
	require.Equal(t, "auto", gjson.GetBytes(provider.proxyBodies[0], "tool_choice.type").String())

	res := rec.Result()
	t.Cleanup(func() { _ = res.Body.Close() })
	require.Equal(t, http.StatusOK, res.StatusCode)
	assert.Equal(t, "tool->auto", res.Header.Get("x-router-tool-choice-downgraded"))
}
