package proxy_test

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"weave-os/router/internal/auth"
	"weave-os/router/internal/ingress"
	"weave-os/router/internal/proxy"
	"weave-os/router/internal/requestcontext"
	"weave-os/router/internal/subscriptions/entitlement"
)

func maxNativeCtx(t *testing.T, app string, installMarker bool) context.Context {
	t.Helper()
	ctx := entitlement.WithProductScope(t.Context(), entitlement.PlanMax)
	if app != "" {
		ctx = context.WithValue(ctx, proxy.ClientIdentityContextKey{}, requestcontext.ClientIdentity{ClientApp: app})
	}
	if installMarker {
		ctx = auth.WithClientModelPassthrough(ctx)
	}
	return ctx
}

const (
	mainLoopFields   = `"max_tokens":4096,"messages":[{"role":"user","content":"hello"}]`
	auxiliaryFields  = `"max_tokens":100,"messages":[{"role":"user","content":"name this chat"}]`
	closedSourceID   = "claude-opus-4-8"
	closedSourceHaiu = "claude-haiku-4-5"
)

func TestMaxNativeDefaultsRouteWhileExplicitSelectionIsRefused(t *testing.T) {
	for _, tc := range []struct {
		name      string
		app       string
		marker    bool
		model     string
		fields    string
		wantServe bool
	}{
		{"claude code main loop pick with install marker is explicit", requestcontext.ClientAppClaudeCode, true, closedSourceID, mainLoopFields, false},
		{"claude code auxiliary default with install marker routes", requestcontext.ClientAppClaudeCode, true, closedSourceHaiu, auxiliaryFields, true},
		{"claude code without install marker is a legacy placeholder and routes", requestcontext.ClientAppClaudeCode, false, closedSourceID, mainLoopFields, true},
		{"unrecognized client is explicit even with the marker", "cursor", true, closedSourceID, mainLoopFields, false},
		{"no client identity is explicit", "", false, closedSourceID, mainLoopFields, false},
		{"claude code asking for weave-auto routes", requestcontext.ClientAppClaudeCode, true, "weave-auto", mainLoopFields, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			svc, attempts := maxLingProxy(t, false, `{"content":"visible answer"}`)
			body := fmt.Sprintf(`{"model":%q,%s}`, tc.model, tc.fields)
			rec, err := driveMaxRequest(svc, maxNativeCtx(t, tc.app, tc.marker), "/v1/messages", body)
			if tc.wantServe {
				require.NoError(t, err)
				assert.Equal(t, 1, *attempts)
				assert.Contains(t, rec.Body.String(), "visible answer")
				return
			}
			cls, ok := proxy.ClassifyDispatchError(err)
			require.True(t, ok, "expected the product refusal, got %v", err)
			assert.Equal(t, ingress.DispatchErrorProductIneligible, cls.Kind)
			assert.Equal(t, http.StatusForbidden, cls.Status)
			assert.Zero(t, *attempts)
		})
	}
}

func TestMaxForceModelHeaderRefusesClosedSourceModel(t *testing.T) {
	svc, attempts := maxLingProxy(t, false, `{"content":"visible answer"}`)
	ctx := maxNativeCtx(t, requestcontext.ClientAppClaudeCode, true)
	body := fmt.Sprintf(`{"model":"weave-auto",%s}`, mainLoopFields)
	req := httptest.NewRequestWithContext(ctx, http.MethodPost, "/v1/messages", strings.NewReader(body))
	req.Header.Set(requestcontext.ForceModelHeader, closedSourceID)

	err := svc.ProxyMessages(ctx, []byte(body), httptest.NewRecorder(), req)

	cls, ok := proxy.ClassifyDispatchError(err)
	require.True(t, ok, "expected a classified refusal, got %v", err)
	assert.True(t, cls.Kind.IsClientError())
	assert.Equal(t, ingress.DispatchErrorProductIneligible, cls.Kind, "forcing a closed-source model on Max returns the billing-docs error")
	assert.Zero(t, *attempts)
}

func TestMaxCodexBaselineRoutesWhileNativeModelSwitchIsRefused(t *testing.T) {
	const switched = `{"type":"message","role":"developer","content":[{"type":"input_text","text":"<model_switch>\nThe user was previously using a different model.\n</model_switch>"}]}`
	for _, tc := range []struct {
		name      string
		input     string
		wantServe bool
	}{
		{"launch model without a switch is a baseline and routes", `[{"type":"message","role":"user","content":"hello"}]`, true},
		{"native model switch is an explicit pick", `[` + switched + `,{"type":"message","role":"user","content":"hello"}]`, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			svc, attempts := maxLingProxy(t, false, `{"content":"visible answer"}`)
			ctx := maxNativeCtx(t, requestcontext.ClientAppCodex, false)
			body := fmt.Sprintf(`{"model":"gpt-5.5","input":%s}`, tc.input)
			req := httptest.NewRequestWithContext(ctx, http.MethodPost, "/v1/responses", strings.NewReader(body))
			req.Header.Set(requestcontext.CodexNativeModelPinHeader, "1")

			err := svc.ProxyOpenAIResponses(ctx, []byte(body), httptest.NewRecorder(), req)

			if tc.wantServe {
				require.NoError(t, err)
				assert.Equal(t, 1, *attempts)
				return
			}
			require.Error(t, err)
			cls, ok := proxy.ClassifyDispatchError(err)
			require.True(t, ok, "expected a classified refusal, got %v", err)
			assert.Equal(t, ingress.DispatchErrorProductIneligible, cls.Kind, "the billing-docs error, not a generic exclusion")
			assert.Zero(t, *attempts)
		})
	}
}

func TestMaxInstallPlaceholderModelsRouteAutomatically(t *testing.T) {
	for _, tc := range []struct {
		name   string
		app    string
		path   string
		model  string
		fields string
	}{
		{"opencode chat placeholder", "opencode", "/v1/chat/completions", "auto", `"messages":[{"role":"user","content":"hello"}]`},
		{"pi messages placeholder", "pi", "/v1/messages", "auto", mainLoopFields},
		{"copilot chat router id", "copilot", "/v1/chat/completions", "weave/auto", `"messages":[{"role":"user","content":"hello"}]`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			svc, attempts := maxLingProxy(t, false, `{"content":"visible answer"}`)
			body := fmt.Sprintf(`{"model":%q,%s}`, tc.model, tc.fields)

			rec, err := driveMaxRequest(svc, maxNativeCtx(t, tc.app, false), tc.path, body)

			require.NoError(t, err)
			assert.Equal(t, 1, *attempts)
			assert.Contains(t, rec.Body.String(), "visible answer")
		})
	}
}

func TestMaxPlaceholderNamesDoNotLaunderRealClosedSourceModels(t *testing.T) {
	for _, model := range []string{"auto-claude-opus-4-8", "weave/claude-opus-4-8", "claude-opus-4-8"} {
		t.Run(model, func(t *testing.T) {
			svc, attempts := maxLingProxy(t, false, `{"content":"visible answer"}`)
			body := fmt.Sprintf(`{"model":%q,"messages":[{"role":"user","content":"hello"}]}`, model)

			_, err := driveMaxRequest(svc, maxNativeCtx(t, "opencode", false), "/v1/chat/completions", body)

			cls, ok := proxy.ClassifyDispatchError(err)
			require.True(t, ok, "expected the product refusal, got %v", err)
			assert.Equal(t, ingress.DispatchErrorProductIneligible, cls.Kind)
			assert.Zero(t, *attempts)
		})
	}
}
