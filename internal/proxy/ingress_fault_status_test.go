package proxy_test

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"weave-os/router/internal/ingress"
	"weave-os/router/internal/providers"
	"weave-os/router/internal/proxy"
	"weave-os/router/internal/router"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestIngressFaultStatus(t *testing.T) {
	for _, endpoint := range []struct {
		path string
		call func(*proxy.Service, context.Context, []byte, http.ResponseWriter, *http.Request) error
	}{
		{"/v1/messages", (*proxy.Service).ProxyMessages},
		{"/v1/chat/completions", (*proxy.Service).ProxyOpenAIChatCompletion},
		{"/v1/responses", (*proxy.Service).ProxyOpenAIResponses},
	} {
		t.Run(endpoint.path, func(t *testing.T) {
			const body = `[]`
			provider := &fakeProvider{}
			svc := makeProxyService(router.Decision{Provider: providers.ProviderAnthropic, Model: "claude-haiku-4-5", Reason: "test"},
				map[string]providers.Client{providers.ProviderAnthropic: provider})
			rec := httptest.NewRecorder()
			req := httptest.NewRequestWithContext(t.Context(), http.MethodPost, endpoint.path, strings.NewReader(body))
			err := endpoint.call(svc, req.Context(), []byte(body), rec, req)
			require.ErrorIs(t, err, ingress.ErrRequestNotJSONObject)
			cls, ok := proxy.ClassifyDispatchError(err)
			require.True(t, ok)
			assert.Equal(t, http.StatusBadRequest, cls.Status)
			assert.Empty(t, provider.proxyBodies)
		})
	}
}
