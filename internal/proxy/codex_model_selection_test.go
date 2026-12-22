package proxy_test

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"testing"

	"weave-os/router/internal/auth"
	"weave-os/router/internal/dispatch"
	"weave-os/router/internal/ingress"
	"weave-os/router/internal/providers"
	"weave-os/router/internal/proxy"
	"weave-os/router/internal/requestcontext"
	"weave-os/router/internal/router"
	"weave-os/router/internal/router/hmm"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/tidwall/gjson"
)

// codexModelSwitchInput is the retained developer fragment Codex records when
// the user changes models with its native /model picker mid-session.
const codexModelSwitchInput = `{"type":"message","role":"developer","content":[{"type":"input_text","text":"<model_switch>\nThe user was previously using a different model. Please continue the conversation according to the following instructions:\n\nYou are GPT-6.\n</model_switch>"}]}`

func TestCodexNativeModelSelection_ForcesModelAndEffort(t *testing.T) {
	provider := &fakeProvider{proxyResponse: func(w http.ResponseWriter) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = io.WriteString(w, `{"id":"resp_1","object":"response","output":[{"type":"message","role":"assistant","status":"completed","content":[{"type":"output_text","text":"ok"}]}]}`)
	}}
	routerStub := &fakeRouter{decision: router.Decision{Provider: providers.ProviderOpenAI, Model: "gpt-5.6-luna", Reason: "fresh"}}
	svc := proxy.WithStrategyPorts(proxy.NewService(routerStub, dispatch.NewClients(map[string]providers.Client{providers.ProviderOpenAI: provider}), nil, nil, false, providers.ProviderOpenAI, "gpt-5.6-sol", nil), hmm.ServingPorts())
	ctx := context.WithValue(context.Background(), proxy.ClientIdentityContextKey{}, requestcontext.ClientIdentity{ClientApp: requestcontext.ClientAppCodex})
	body := []byte(`{"model":"gpt-6-sol","input":[` + codexModelSwitchInput + `,{"type":"message","role":"user","content":"review this change"}],"reasoning":{"effort":"max"}}`)
	req := httptest.NewRequestWithContext(t.Context(), http.MethodPost, "/v1/responses", nil)
	req.Header.Set(requestcontext.CodexNativeModelPinHeader, "1")
	req.Header.Set("Authorization", "Bearer subscription-token")
	req.Header.Set("ChatGPT-Account-ID", "account-123")
	rec := httptest.NewRecorder()
	require.NoError(t, svc.ProxyOpenAIResponses(ctx, body, rec, req))
	assert.Zero(t, routerStub.routeCalls, "native selection must bypass automatic scoring")
	assert.Equal(t, "gpt-6-sol", rec.Header().Get(requestcontext.HeaderRouterModel))
	require.Len(t, provider.proxyBodies, 1)
	require.Len(t, provider.proxyCreds, 1)
	require.NotNil(t, provider.proxyCreds[0])
	assert.True(t, provider.proxyCreds[0].OAuth)
	assert.Equal(t, []byte("account-123"), provider.proxyCreds[0].AccountID)
	assert.Equal(t, providers.EndpointResponses, provider.proxyEndpoints[0])
	assert.Equal(t, "gpt-6-sol", gjson.GetBytes(provider.proxyBodies[0], "model").String())
	assert.Equal(t, "max", gjson.GetBytes(provider.proxyBodies[0], "reasoning.effort").String())
}

func TestCodexNativeModelSelection_AutomaticAndLegacyStillScore(t *testing.T) {
	for _, tc := range []struct {
		name     string
		model    string
		optIn    bool
		switched bool
		want     string
	}{
		{name: "automatic choice", model: proxy.CodexAutomaticModel, optIn: true, switched: true, want: proxy.CodexAutomaticModel},
		{name: "hmm router choice", model: string(router.ModelHMM), optIn: true, switched: true, want: string(router.ModelHMM)},
		{name: "qwen router choice", model: string(router.ModelQwen), optIn: true, switched: true, want: string(router.ModelQwen)},
		{name: "older install", model: "gpt-6-sol", optIn: false, switched: true, want: "gpt-6-sol"},
		// A model the session launched with (config.toml or an SDK thread
		// option) is a baseline, not a /model choice; only a switch pins.
		{name: "launch model without switch", model: "gpt-6-sol", optIn: true, switched: false, want: "gpt-6-sol"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			provider := &fakeProvider{proxyResponse: func(w http.ResponseWriter) {
				w.Header().Set("Content-Type", "application/json")
				_, _ = io.WriteString(w, `{"id":"resp_1","object":"response","output":[{"type":"message","role":"assistant","status":"completed","content":[{"type":"output_text","text":"ok"}]}]}`)
			}}
			routerStub := &fakeRouter{decision: router.Decision{Provider: providers.ProviderOpenAI, Model: "gpt-5.6-luna", Reason: "fresh"}}
			svc := proxy.WithStrategyPorts(proxy.NewService(routerStub, dispatch.NewClients(map[string]providers.Client{providers.ProviderOpenAI: provider}), nil, nil, false, providers.ProviderOpenAI, "gpt-5.6-sol", nil), hmm.ServingPorts())
			ctx := context.WithValue(context.Background(), proxy.ClientIdentityContextKey{}, requestcontext.ClientIdentity{ClientApp: requestcontext.ClientAppCodex})
			input := `[{"type":"message","role":"user","content":"review this change"}]`
			if tc.switched {
				input = `[` + codexModelSwitchInput + `,{"type":"message","role":"user","content":"review this change"}]`
			}
			body := []byte(`{"model":"` + tc.model + `","input":` + input + `,"reasoning":{"effort":"max"}}`)
			req := httptest.NewRequestWithContext(t.Context(), http.MethodPost, "/v1/responses", nil)
			if tc.optIn {
				req.Header.Set(requestcontext.CodexNativeModelPinHeader, "1")
			}
			rec := httptest.NewRecorder()
			require.NoError(t, svc.ProxyOpenAIResponses(ctx, body, rec, req))
			assert.Positive(t, routerStub.routeCalls, "automatic routing must still invoke the scorer")
			require.NotNil(t, routerStub.capturedReq)
			assert.Equal(t, tc.want, routerStub.capturedReq.RequestedModel)
			assert.Equal(t, "gpt-5.6-luna", rec.Header().Get(requestcontext.HeaderRouterModel))
		})
	}
}

// codexModelInstructionsInput is the developer fragment Codex records for a
// /model switch when its catalog came from model_catalog_url.
const codexModelInstructionsInput = `{"type":"message","role":"developer","content":[{"type":"input_text","text":"<model_instructions>\nThe current model is gpt-6-sol.\n</model_instructions>"}]}`

func TestCodexNativeModelSelection_ModelInstructionsPinOnlyForCatalogClients(t *testing.T) {
	for _, tc := range []struct {
		name          string
		catalogClient bool
		wantPinned    bool
	}{
		{name: "catalog client switch pins", catalogClient: true, wantPinned: true},
		// Installs without the catalog header see <model_instructions> for
		// other base-instruction changes, so their launch model keeps routing.
		{name: "older install keeps routing", catalogClient: false, wantPinned: false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			provider := &fakeProvider{proxyResponse: func(w http.ResponseWriter) {
				w.Header().Set("Content-Type", "application/json")
				_, _ = io.WriteString(w, `{"id":"resp_1","object":"response","output":[{"type":"message","role":"assistant","status":"completed","content":[{"type":"output_text","text":"ok"}]}]}`)
			}}
			routerStub := &fakeRouter{decision: router.Decision{Provider: providers.ProviderOpenAI, Model: "gpt-5.6-luna", Reason: "fresh"}}
			svc := proxy.WithStrategyPorts(proxy.NewService(routerStub, dispatch.NewClients(map[string]providers.Client{providers.ProviderOpenAI: provider}), nil, nil, false, providers.ProviderOpenAI, "gpt-5.6-sol", nil), hmm.ServingPorts())
			ctx := context.WithValue(context.Background(), proxy.ClientIdentityContextKey{}, requestcontext.ClientIdentity{ClientApp: requestcontext.ClientAppCodex})
			body := []byte(`{"model":"gpt-6-sol","input":[` + codexModelInstructionsInput + `,{"type":"message","role":"user","content":"review this change"}]}`)
			req := httptest.NewRequestWithContext(t.Context(), http.MethodPost, "/v1/responses", nil)
			req.Header.Set(requestcontext.CodexNativeModelPinHeader, "1")
			if tc.catalogClient {
				req.Header.Set(ingress.CodexModelCatalogHeader, "1")
			}
			rec := httptest.NewRecorder()
			require.NoError(t, svc.ProxyOpenAIResponses(ctx, body, rec, req))
			if tc.wantPinned {
				assert.Zero(t, routerStub.routeCalls, "a catalog client's /model switch must bypass scoring")
				assert.Equal(t, "gpt-6-sol", rec.Header().Get(requestcontext.HeaderRouterModel))
				return
			}
			assert.Positive(t, routerStub.routeCalls, "an older install's launch model must still be scored")
			assert.Equal(t, "gpt-5.6-luna", rec.Header().Get(requestcontext.HeaderRouterModel))
		})
	}
}

func TestCodexClientModelPassthrough_ServesLaunchModelWithoutSwitch(t *testing.T) {
	for _, tc := range []struct {
		name              string
		model             string
		presetPassthrough bool
		catalogHeader     bool
		wantPassthrough   bool
		wantModel         string
	}{
		{
			name:              "passthrough header serves named launch model",
			model:             "gpt-6.3-astra",
			presetPassthrough: true,
			wantPassthrough:   true,
			wantModel:         "gpt-6.3-astra",
		},
		{
			name:            "catalog header serves named launch model without reinstall",
			model:           "gpt-6.3-astra",
			catalogHeader:   true,
			wantPassthrough: true,
			wantModel:       "gpt-6.3-astra",
		},
		{
			name:              "codex-auto-review still routes even when passthrough header was set",
			model:             "codex-auto-review",
			presetPassthrough: true,
			wantPassthrough:   false,
			wantModel:         "gpt-6.2-sol",
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			provider := &fakeProvider{proxyResponse: func(w http.ResponseWriter) {
				w.Header().Set("Content-Type", "application/json")
				_, _ = io.WriteString(w, `{"id":"resp_1","object":"response","output":[{"type":"message","role":"assistant","status":"completed","content":[{"type":"output_text","text":"ok"}]}]}`)
			}}
			routerStub := &fakeRouter{decision: router.Decision{Provider: providers.ProviderOpenAI, Model: "gpt-6.2-sol", Reason: "fresh"}}
			svc := proxy.WithStrategyPorts(proxy.NewService(routerStub, dispatch.NewClients(map[string]providers.Client{providers.ProviderOpenAI: provider}), nil, nil, false, providers.ProviderOpenAI, "gpt-6.2-sol", nil), hmm.ServingPorts())
			ctx := context.WithValue(context.Background(), proxy.ClientIdentityContextKey{}, requestcontext.ClientIdentity{ClientApp: requestcontext.ClientAppCodex})
			if tc.presetPassthrough {
				ctx = auth.WithClientModelPassthrough(ctx)
			}
			body := []byte(`{"model":"` + tc.model + `","input":[{"type":"message","role":"user","content":"edit this site"}],"reasoning":{"effort":"max"}}`)
			req := httptest.NewRequestWithContext(t.Context(), http.MethodPost, "/v1/responses", nil)
			if tc.catalogHeader {
				req.Header.Set(ingress.CodexModelCatalogHeader, "1")
			}
			rec := httptest.NewRecorder()
			require.NoError(t, svc.ProxyOpenAIResponses(ctx, body, rec, req))
			if tc.wantPassthrough {
				assert.Zero(t, routerStub.routeCalls, "client-selected Codex model must bypass automatic routing")
			} else {
				assert.Positive(t, routerStub.routeCalls, "automatic Codex model must still be routed")
			}
			assert.Equal(t, tc.wantModel, rec.Header().Get(requestcontext.HeaderRouterModel))
			require.Len(t, provider.proxyBodies, 1)
			assert.Equal(t, providers.EndpointResponses, provider.proxyEndpoints[0])
			assert.Equal(t, tc.wantModel, gjson.GetBytes(provider.proxyBodies[0], "model").String())
			assert.Equal(t, "max", gjson.GetBytes(provider.proxyBodies[0], "reasoning.effort").String())
		})
	}
}
