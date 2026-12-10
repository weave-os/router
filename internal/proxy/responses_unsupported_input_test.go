package proxy_test

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/tidwall/gjson"

	"weave-os/router/internal/dispatch"
	"weave-os/router/internal/ingress"
	"weave-os/router/internal/providers"
	"weave-os/router/internal/proxy"
	"weave-os/router/internal/requestcontext"
	"weave-os/router/internal/router/hmm"
	"weave-os/router/internal/router/policy"
)

func TestProxyOpenAIResponses_UnsupportedInputItemsRenderPrecise400HTTPResponse(t *testing.T) {
	cases := []struct {
		name         string
		body         string
		wantItemType string
		wantPath     string
	}{
		{
			name:         "item_reference",
			body:         `{"model":"weave-auto","input":[{"type":"item_reference","id":"msg_123"}]}`,
			wantItemType: "item_reference",
			wantPath:     "input.0",
		},
		{
			name:         "computer_call_output",
			body:         `{"model":"weave-auto","input":[{"type":"computer_call_output","call_id":"call_1","output":{"type":"computer_screenshot","image_url":"https://example.test/screen.png"}}]}`,
			wantItemType: "computer_call_output",
			wantPath:     "input.0",
		},
		{
			name:         "custom_tool_call_output",
			body:         `{"model":"weave-auto","input":[{"type":"custom_tool_call_output","call_id":"call_1","output":"ok"}]}`,
			wantItemType: "custom_tool_call_output",
			wantPath:     "input.0",
		},
		{
			name:         "reasoning_without_portable_form",
			body:         `{"model":"weave-auto","input":[{"type":"reasoning","id":"rs_1","encrypted_content":"opaque"}]}`,
			wantItemType: "reasoning",
			wantPath:     "input.0",
		},
		{
			name:         "input_file",
			body:         `{"model":"weave-auto","input":[{"type":"message","role":"user","content":[{"type":"input_file","file_id":"file_123"}]}]}`,
			wantItemType: "input_file",
			wantPath:     "input.0.content.0",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			fr := &fakeRouter{err: policy.ErrNoRoutableModels}
			svc := proxy.WithStrategyPorts(proxy.NewService(fr, dispatch.NewClients(map[string]providers.Client{
				providers.ProviderAnthropic: &fakeProvider{},
			}), nil, nil, false, "", "", nil), hmm.ServingPorts())

			rec := httptest.NewRecorder()
			req := httptest.NewRequestWithContext(context.Background(), http.MethodPost, requestcontext.RoutePathResponses, strings.NewReader(tc.body))
			require.NoError(t, goldenIngressSurfaces[ingressResponses].serve(svc, context.Background(), []byte(tc.body), rec, req))

			assert.Equal(t, http.StatusBadRequest, rec.Code)
			assert.Equal(t, "false", rec.Header().Get("x-should-retry"))
			assert.Equal(t, "invalid_request_error", gjson.GetBytes(rec.Body.Bytes(), "error.type").Str)
			assert.Equal(t, ingress.OpenAIUnsupportedInputItemCode, gjson.GetBytes(rec.Body.Bytes(), "error.code").Str)
			msg := gjson.GetBytes(rec.Body.Bytes(), "error.message").Str
			assert.Contains(t, msg, tc.wantItemType)
			assert.Contains(t, msg, tc.wantPath)
		})
	}
}

func TestProxyOpenAIResponses_ImageLimitRejectionIsNotRelabelledAsUnsupportedInput(t *testing.T) {
	fr := &fakeRouter{err: policy.ErrImageLimitExceeded}
	svc := proxy.WithStrategyPorts(proxy.NewService(fr, dispatch.NewClients(map[string]providers.Client{
		providers.ProviderAnthropic: &fakeProvider{},
		providers.ProviderOpenAI:    &fakeProvider{},
	}), nil, nil, false, "", "", nil), hmm.ServingPorts())

	body := `{"model":"weave-auto","input":[{"type":"item_reference","id":"msg_123"}]}`
	rec := httptest.NewRecorder()
	req := httptest.NewRequestWithContext(context.Background(), http.MethodPost, requestcontext.RoutePathResponses, strings.NewReader(body))
	require.NoError(t, goldenIngressSurfaces[ingressResponses].serve(svc, context.Background(), []byte(body), rec, req))

	assert.Equal(t, http.StatusBadRequest, rec.Code)
	assert.Empty(t, gjson.GetBytes(rec.Body.Bytes(), "error.code").Str)
	assert.Contains(t, gjson.GetBytes(rec.Body.Bytes(), "error.message").Str, "more images")
}

func TestProxyOpenAIResponses_PlainTextNoRoutableModelsKeepsOrgError(t *testing.T) {
	fr := &fakeRouter{err: policy.ErrNoRoutableModels}
	svc := proxy.WithStrategyPorts(proxy.NewService(fr, dispatch.NewClients(map[string]providers.Client{
		providers.ProviderAnthropic: &fakeProvider{},
	}), nil, nil, false, "", "", nil), hmm.ServingPorts())

	body := `{"model":"weave-auto","input":"hello"}`
	rec := httptest.NewRecorder()
	req := httptest.NewRequestWithContext(context.Background(), http.MethodPost, requestcontext.RoutePathResponses, strings.NewReader(body))
	require.NoError(t, goldenIngressSurfaces[ingressResponses].serve(svc, context.Background(), []byte(body), rec, req))

	assert.Equal(t, http.StatusBadRequest, rec.Code)
	assert.Empty(t, gjson.GetBytes(rec.Body.Bytes(), "error.code").Str)
	assert.Contains(t, gjson.GetBytes(rec.Body.Bytes(), "error.message").Str, "No model is routable")
}
