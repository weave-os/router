package proxy_test

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"testing"

	"weave-os/router/internal/dispatch"
	"weave-os/router/internal/providers"
	"weave-os/router/internal/proxy"
	"weave-os/router/internal/router"
	"weave-os/router/internal/router/hmm"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/tidwall/gjson"
)

func TestProxyOpenAIResponses_PreviousResponseContinuationStaysOnNativeOpenAI(t *testing.T) {
	body := []byte(`{"model":"gpt-6.1-sol","previous_response_id":"resp_prior","input":[{"type":"message","role":"user","content":[{"type":"input_text","text":"now add tests"}]}]}`)
	for name, ctx := range map[string]context.Context{
		"responses client": context.Background(),
		"codex":            codexClientCtx(),
	} {
		t.Run(name, func(t *testing.T) {
			native := &fakeProvider{proxyResponse: func(w http.ResponseWriter) {
				w.Header().Set("Content-Type", "application/json")
				_, _ = io.WriteString(w, `{"id":"resp_next","object":"response","status":"completed","output":[{"type":"message","role":"assistant","content":[{"type":"output_text","text":"Tests added"}]}]}`)
			}}
			fr := &fakeRouter{decision: router.Decision{Provider: providers.ProviderOpenAI, Model: "gpt-6.1-sol"}}
			svc := proxy.WithStrategyPorts(proxy.NewService(fr, dispatch.NewClients(map[string]providers.Client{
				providers.ProviderOpenAI: native, providers.ProviderAnthropic: &fakeProvider{},
			}), nil, nil, false, providers.ProviderOpenAI, "gpt-6.1-sol", nil), hmm.ServingPorts())

			req := httptest.NewRequestWithContext(ctx, http.MethodPost, "/v1/responses", nil)
			require.NoError(t, svc.ProxyOpenAIResponses(ctx, body, httptest.NewRecorder(), req))
			require.NotNil(t, fr.capturedReq)
			assert.Equal(t, map[string]struct{}{providers.ProviderOpenAI: {}}, fr.capturedReq.EnabledProviders)
			require.Len(t, native.proxyBodies, 1)
			assert.Equal(t, "resp_prior", gjson.GetBytes(native.proxyBodies[0], "previous_response_id").Str)
			assert.Equal(t, providers.EndpointResponses, native.proxyEndpoints[0])

			translatedUpstream := &fakeProvider{}
			translatedOnly := proxy.WithStrategyPorts(proxy.NewService(&fakeRouter{decision: router.Decision{Provider: providers.ProviderAnthropic, Model: "claude-opus-5-5"}}, dispatch.NewClients(map[string]providers.Client{
				providers.ProviderAnthropic: translatedUpstream,
			}), nil, nil, false, providers.ProviderAnthropic, "claude-opus-5-5", nil), hmm.ServingPorts())

			req = httptest.NewRequestWithContext(ctx, http.MethodPost, "/v1/responses", nil)
			err := translatedOnly.ProxyOpenAIResponses(ctx, body, httptest.NewRecorder(), req)
			require.ErrorIs(t, err, proxy.ErrTranslationCompatibleProviderUnavailable)
			assert.Empty(t, translatedUpstream.proxyBodies, "a translated target would answer from the new input alone")
		})
	}
}
