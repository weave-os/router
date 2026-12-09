package proxy_test

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"weave-os/router/internal/flags"
	"weave-os/router/internal/ingress"
	"weave-os/router/internal/providers"
	"weave-os/router/internal/proxy"
	"weave-os/router/internal/router"

	"github.com/stretchr/testify/assert"
)

func TestIngressFaultStatus(t *testing.T) {
	for _, endpoint := range []struct {
		path, provider, model, response string
		call                            func(*proxy.Service, context.Context, []byte, http.ResponseWriter, *http.Request) error
		empty, malformed                string
	}{
		{"/v1/messages", providers.ProviderAnthropic, "claude-haiku-4-5", `{"type":"message","role":"assistant","content":[{"type":"text","text":"ok"}]}`,
			(*proxy.Service).ProxyMessages, `"messages":[]`, `"messages":[{"role":"user","content":"hi"}]`},
		{"/v1/chat/completions", providers.ProviderOpenAI, "gpt-4o", `{"id":"chatcmpl_test","object":"chat.completion","choices":[{"index":0,"message":{"role":"assistant","content":"ok"},"finish_reason":"stop"}]}`,
			(*proxy.Service).ProxyOpenAIChatCompletion, `"messages":[]`, `"messages":[{"role":"user","content":"hi"}]`},
		{"/v1/responses", providers.ProviderOpenAI, "gpt-5.5", `{"id":"resp_test","object":"response","output":[{"type":"message","role":"assistant","status":"completed","content":[{"type":"output_text","text":"ok"}]}]}`,
			(*proxy.Service).ProxyOpenAIResponses, `"input":[]`, `"input":"hi"`},
	} {
		for name, body := range map[string]string{
			"empty":               `{"model":"` + endpoint.model + `",` + endpoint.empty + `}`,
			"invalid_token_limit": `{"model":"` + endpoint.model + `",` + endpoint.malformed + `,"max_tokens":"abc"}`,
			"non_object":          `[]`,
		} {
			t.Run(endpoint.path+"/"+name, func(t *testing.T) {
				provider := &fakeProvider{proxyResponse: func(writer http.ResponseWriter) {
					writer.Header().Set("Content-Type", "application/json")
					_, _ = io.WriteString(writer, endpoint.response)
				}}
				svc := makeProxyService(router.Decision{Provider: endpoint.provider, Model: endpoint.model, Reason: "test"},
					map[string]providers.Client{endpoint.provider: provider})
				ctx := flags.WithOverrides(t.Context(), flags.Overrides{Bools: map[flags.Key]bool{flags.KeyOpenAIResponsesBroad: false}})
				rec := httptest.NewRecorder()
				req := httptest.NewRequestWithContext(ctx, http.MethodPost, endpoint.path, strings.NewReader(body))
				err := endpoint.call(svc, ctx, []byte(body), rec, req)
				status := rec.Code
				if err != nil {
					status = http.StatusBadGateway
					if cls, ok := proxy.ClassifyDispatchError(err); ok {
						status = cls.Status
					}
				}
				t.Logf("direct proxy status: %d (error: %v)", status, err)
				if name == "non_object" {
					assert.ErrorIs(t, err, ingress.ErrRequestNotJSONObject)
					assert.Equal(t, http.StatusBadRequest, status)
					assert.Empty(t, provider.proxyBodies)
				} else {
					assert.Contains(t, []int{http.StatusOK, http.StatusBadRequest, http.StatusBadGateway}, status)
				}
			})
		}
	}
}
