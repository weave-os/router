package proxy_test

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"weave-os/router/internal/dispatch"
	"weave-os/router/internal/providers"
	"weave-os/router/internal/proxy"
	"weave-os/router/internal/router"
	"weave-os/router/internal/router/hmm"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

const restrictedToolCallersFirstTurn = `{
	"model":"claude-opus-4-8","max_tokens":1024,
	"tools":[
		{"type":"code_execution_20260120","name":"code_execution"},
		{"name":"lookup","allowed_callers":["code_execution_20260120"],"input_schema":{"type":"object"}}
	],
	"messages":[{"role":"user","content":"Look up the values in a program."}]
}`

func TestService_RestrictedToolCallersConstrainFirstTurnRouting(t *testing.T) {
	for _, tt := range []struct {
		mode proxy.TranslationCompatibilityMode
		want map[string]struct{}
	}{
		{proxy.TranslationCompatibilityOff, map[string]struct{}{providers.ProviderAnthropic: {}, providers.ProviderOpenAI: {}}},
		{proxy.TranslationCompatibilityShadow, map[string]struct{}{providers.ProviderAnthropic: {}, providers.ProviderOpenAI: {}}},
		{proxy.TranslationCompatibilityEnforce, map[string]struct{}{providers.ProviderAnthropic: {}}},
	} {
		t.Run(string(tt.mode), func(t *testing.T) {
			fr := &fakeRouter{decision: router.Decision{
				Provider: providers.ProviderAnthropic,
				Model:    "claude-opus-4-8",
				Reason:   "hmm_policy",
			}}
			svc := proxy.WithStrategyPorts(proxy.NewService(
				fr,
				dispatch.NewClients(map[string]providers.Client{
					providers.ProviderAnthropic: &fakeProvider{},
					providers.ProviderOpenAI:    &fakeProvider{},
				}),
				nil,
				nil,
				false,
				providers.ProviderAnthropic,
				"claude-haiku-4-5",
				nil), hmm.ServingPorts()).
				WithIngress(scopedSearchFormats()).
				WithTranslationCompatibilityMode(tt.mode)

			rec := httptest.NewRecorder()
			httpReq := httptest.NewRequestWithContext(t.Context(), http.MethodPost, "/v1/messages", strings.NewReader(""))
			require.NoError(t, svc.ProxyMessages(authedCtx(uuid.New().String()), []byte(restrictedToolCallersFirstTurn), rec, httpReq))

			require.NotNil(t, fr.capturedReq)
			assert.False(t, fr.capturedReq.TranslationRequirements.CitationsOrSearch,
				"an advertised but unused server tool is released by search scoping")
			assert.True(t, fr.capturedReq.TranslationRequirements.RestrictedToolCallers)
			assert.Equal(t, tt.want, fr.capturedReq.EnabledProviders)
		})
	}
}
