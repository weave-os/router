package proxy_test

import (
	"context"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/tidwall/gjson"

	"weave-os/router/internal/billing"
	"weave-os/router/internal/providers"
	"weave-os/router/internal/providers/openaicompat"
	"weave-os/router/internal/proxy"
	"weave-os/router/internal/requestcontext"
	"weave-os/router/internal/router"
	"weave-os/router/internal/subscriptions/entitlement"
)

const maxLing = "inclusionai/ling-3.0-flash"

func TestMaxCatalogUsesEligibleRouterModels(t *testing.T) {
	upstream := &fakeProvider{passthroughResponse: func(_ context.Context, w http.ResponseWriter) error {
		_, err := io.WriteString(w, `{"data":[{"id":"claude-opus-4-8"}]}`)
		return err
	}}
	svc := makeProxyService(router.Decision{}, map[string]providers.Client{
		providers.ProviderAnthropic: upstream, providers.ProviderDeepInfra: &fakeProvider{},
	}).WithDeploymentKeyedProviders(map[string]struct{}{providers.ProviderAnthropic: {}, providers.ProviderDeepInfra: {}}).
		WithAvailableModels(map[string]struct{}{maxLing: {}, "claude-opus-4-8": {}})
	ctx := entitlement.WithProductScope(t.Context(), entitlement.PlanMax)
	req := httptest.NewRequestWithContext(ctx, http.MethodGet, "/v1/models", nil)
	rec := httptest.NewRecorder()

	require.NoError(t, svc.PassthroughToProvider(ctx, nil, rec, req))
	assert.Equal(t, http.StatusOK, rec.Code)
	assert.Equal(t, "list", gjson.GetBytes(rec.Body.Bytes(), "object").String())
	assert.Equal(t, []string{maxLing, "weave-auto"}, modelIDs(rec.Body.Bytes()))
	assert.Empty(t, upstream.passthroughCreds)
}

func modelIDs(body []byte) (ids []string) {
	for _, item := range gjson.GetBytes(body, "data").Array() {
		ids = append(ids, item.Get("id").String())
	}
	return ids
}

func TestMaxDirectRequestsRefuseBeforeDispatch(t *testing.T) {
	for _, tc := range []struct{ path, model, fields string }{
		{"/v1/messages", "claude-opus-4-8", `"max_tokens":30,"messages":[{"role":"user","content":"hello"}]`},
		{"/v1/chat/completions", "gpt-5.5", `"messages":[{"role":"user","content":"hello"}]`},
		{"/v1/responses", "gpt-5.5", `"input":"hello"`},
	} {
		t.Run(tc.path, func(t *testing.T) {
			svc, attempts := maxLingProxy(t, false, `{"content":"visible answer"}`)
			ctx := entitlement.WithProductScope(t.Context(), entitlement.PlanMax)
			body := fmt.Sprintf(`{"model":%q,%s}`, tc.model, tc.fields)
			_, err := driveMaxRequest(svc, ctx, tc.path, body)
			cls, ok := proxy.ClassifyDispatchError(err)
			assert.True(t, ok, "expected the existing product refusal, got %v", err)
			assert.Equal(t, http.StatusForbidden, cls.Status)
			assert.Contains(t, cls.Message, "not included in your plan")
			assert.Zero(t, *attempts)
		})
	}
}

func TestLingThinkingNeverEntersVisibleAnswer(t *testing.T) {
	for _, stream := range []bool{false, true} {
		for _, path := range []string{"/v1/messages", "/v1/chat/completions", "/v1/responses"} {
			t.Run(fmt.Sprintf("%s/stream=%t", path, stream), func(t *testing.T) {
				svc, attempts := maxLingProxy(t, stream, `{"reasoning_content":"explicit reasoning ", "content":"<think>inline reasoning</think>visible answer"}`)
				fields := `"messages":[{"role":"user","content":"hello"}],"max_tokens":30`
				if path == "/v1/responses" {
					fields = `"input":"hello"`
				}
				body := fmt.Sprintf(`{"model":"weave-auto","stream":%t,%s}`, stream, fields)
				rec, err := driveMaxRequest(svc, t.Context(), path, body)
				require.NoError(t, err)
				require.Equal(t, 1, *attempts)
				reply, reasoning := replyAndReasoning(path, rec.Body.String(), stream)
				assert.True(t, strings.HasSuffix(reply, "visible answer"), "reply text ends with the answer; the router may prepend its own routing notice: %q", reply)
				assert.NotContains(t, reply, "inline reasoning")
				assert.NotContains(t, reply, "explicit reasoning")
				assert.Contains(t, reasoning, "explicit reasoning", "a provider's own reasoning channel is preserved")
				assert.Contains(t, reasoning, "inline reasoning", "inline thinking is converted to the reasoning channel, not discarded")
			})
		}
	}
}

type replyChannels struct{ text, thought strings.Builder }

func replyAndReasoning(path, body string, stream bool) (reply, reasoning string) {
	var channels replyChannels
	for _, frame := range responseFrames(body, stream) {
		switch path {
		case "/v1/chat/completions":
			channels.addChat(frame, stream)
		case "/v1/messages":
			channels.addMessages(frame, stream)
		case "/v1/responses":
			channels.addResponses(frame, stream)
		}
	}
	return channels.text.String(), channels.thought.String()
}

func responseFrames(body string, stream bool) []gjson.Result {
	if !stream {
		return []gjson.Result{gjson.Parse(body)}
	}
	var frames []gjson.Result
	for _, line := range strings.Split(body, "\n") {
		if data, ok := strings.CutPrefix(line, "data: "); ok && data != "[DONE]" {
			frames = append(frames, gjson.Parse(data))
		}
	}
	return frames
}

func (c *replyChannels) addChat(frame gjson.Result, stream bool) {
	field := "choices.0.message."
	if stream {
		field = "choices.0.delta."
	}
	c.text.WriteString(frame.Get(field + "content").String())
	c.thought.WriteString(frame.Get(field + "reasoning_content").String())
}

func (c *replyChannels) addMessages(frame gjson.Result, stream bool) {
	if stream {
		c.text.WriteString(frame.Get("delta.text").String())
		c.thought.WriteString(frame.Get("delta.thinking").String())
		return
	}
	for _, block := range frame.Get("content").Array() {
		c.text.WriteString(block.Get("text").String())
		c.thought.WriteString(block.Get("thinking").String())
	}
}

func (c *replyChannels) addResponses(frame gjson.Result, stream bool) {
	if stream {
		switch frame.Get("type").String() {
		case "response.output_text.delta":
			c.text.WriteString(frame.Get("delta").String())
		case "response.reasoning_summary_text.delta", "response.reasoning_text.delta":
			c.thought.WriteString(frame.Get("delta").String())
		}
		return
	}
	for _, item := range frame.Get("output").Array() {
		for _, part := range item.Get("content").Array() {
			c.text.WriteString(part.Get("text").String())
		}
		for _, part := range item.Get("summary").Array() {
			c.thought.WriteString(part.Get("text").String())
		}
	}
}

func driveMaxRequest(svc *proxy.Service, ctx context.Context, path, body string) (*httptest.ResponseRecorder, error) {
	req := httptest.NewRequestWithContext(ctx, http.MethodPost, path, strings.NewReader(body))
	rec := httptest.NewRecorder()
	call := svc.ProxyOpenAIChatCompletion
	switch path {
	case "/v1/messages":
		call = svc.ProxyMessages
	case "/v1/responses":
		call = svc.ProxyOpenAIResponses
	}
	return rec, call(ctx, []byte(body), rec, req)
}

func maxLingProxy(t *testing.T, stream bool, message string) (*proxy.Service, *int) {
	t.Helper()
	attempts := 0
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		attempts++
		if stream {
			w.Header().Set("Content-Type", "text/event-stream")
			_, _ = fmt.Fprintf(w, "data: {\"id\":\"c1\",\"choices\":[{\"index\":0,\"delta\":%s,\"finish_reason\":null}]}\n\ndata: {\"id\":\"c1\",\"choices\":[{\"index\":0,\"delta\":{},\"finish_reason\":\"stop\"}]}\n\ndata: [DONE]\n\n", message)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = fmt.Fprintf(w, `{"id":"c1","model":%q,"choices":[{"index":0,"message":%s,"finish_reason":"stop"}]}`, maxLing, message)
	}))
	t.Cleanup(upstream.Close)
	client := openaicompat.NewClient("synthetic-key", upstream.URL)
	svc := makeProxyService(router.Decision{Model: maxLing, Provider: providers.ProviderDeepInfra}, map[string]providers.Client{providers.ProviderDeepInfra: client}).
		WithDeploymentKeyedProviders(map[string]struct{}{providers.ProviderDeepInfra: {}}).
		WithAvailableModels(map[string]struct{}{maxLing: {}})
	return svc, &attempts
}

func maxDiscovery(t *testing.T, svc *proxy.Service, path string, header http.Header) *httptest.ResponseRecorder {
	t.Helper()
	ctx := entitlement.WithProductScope(t.Context(), entitlement.PlanMax)
	req := httptest.NewRequestWithContext(ctx, http.MethodGet, path, nil)
	for name, values := range header {
		req.Header[name] = values
	}
	rec := httptest.NewRecorder()
	require.NoError(t, svc.PassthroughToProvider(ctx, nil, rec, req))
	return rec
}

func TestMaxAnthropicShapedDiscoveryListsOnlyServableEligibleModels(t *testing.T) {
	upstream := &fakeProvider{}
	svc := makeProxyService(router.Decision{}, map[string]providers.Client{
		providers.ProviderAnthropic: upstream, providers.ProviderDeepInfra: &fakeProvider{},
	}).WithDeploymentKeyedProviders(map[string]struct{}{providers.ProviderAnthropic: {}, providers.ProviderDeepInfra: {}}).
		WithAvailableModels(map[string]struct{}{maxLing: {}, "claude-opus-4-8": {}})
	anthropicHeaders := http.Header{"Anthropic-Version": {"2023-06-01"}}

	list := maxDiscovery(t, svc, "/v1/models", anthropicHeaders)

	assert.Equal(t, http.StatusOK, list.Code)
	assert.Empty(t, gjson.GetBytes(list.Body.Bytes(), "object").String(), "Anthropic listings carry no OpenAI object field")
	assert.Equal(t, []string{maxLing, "weave-auto"}, modelIDs(list.Body.Bytes()))
	assert.Equal(t, "model", gjson.GetBytes(list.Body.Bytes(), "data.0.type").String())
	assert.False(t, gjson.GetBytes(list.Body.Bytes(), "has_more").Bool())
	assert.Equal(t, maxLing, gjson.GetBytes(list.Body.Bytes(), "first_id").String())
	assert.Equal(t, "weave-auto", gjson.GetBytes(list.Body.Bytes(), "last_id").String())
	assert.Empty(t, upstream.passthroughCreds, "the restricted listing is answered locally, never from the upstream catalog")

	eligible := maxDiscovery(t, svc, "/v1/models/"+maxLing, anthropicHeaders)
	assert.Equal(t, http.StatusOK, eligible.Code)
	assert.Equal(t, "model", gjson.GetBytes(eligible.Body.Bytes(), "type").String())
	closed := maxDiscovery(t, svc, "/v1/models/claude-opus-4-8", anthropicHeaders)
	assert.Equal(t, http.StatusNotFound, closed.Code)
	assert.Equal(t, "not_found_error", gjson.GetBytes(closed.Body.Bytes(), "error.type").String())
}

func TestMaxDiscoveryOmitsModelsNoEnabledProviderCanServe(t *testing.T) {
	svc := makeProxyService(router.Decision{}, map[string]providers.Client{providers.ProviderAnthropic: &fakeProvider{}}).
		WithDeploymentKeyedProviders(map[string]struct{}{providers.ProviderAnthropic: {}}).
		WithAvailableModels(map[string]struct{}{maxLing: {}, "claude-opus-4-8": {}})

	for name, header := range map[string]http.Header{"openai shape": {}, "anthropic shape": {"Anthropic-Version": {"2023-06-01"}}} {
		t.Run(name, func(t *testing.T) {
			list := maxDiscovery(t, svc, "/v1/models", header)
			assert.Equal(t, http.StatusOK, list.Code)
			assert.Empty(t, modelIDs(list.Body.Bytes()), "an eligible model with no servable provider, and weave-auto, must not be advertised")
			assert.Equal(t, http.StatusNotFound, maxDiscovery(t, svc, "/v1/models/"+maxLing, header).Code)
		})
	}
}

func TestMaxDiscoveryHonorsRequestEligibilityForTheCaller(t *testing.T) {
	svc := makeProxyService(router.Decision{}, map[string]providers.Client{providers.ProviderDeepInfra: &fakeProvider{}}).
		WithDeploymentKeyedProviders(map[string]struct{}{providers.ProviderDeepInfra: {}}).
		WithAvailableModels(map[string]struct{}{maxLing: {}})
	ctx := entitlement.WithProductScope(t.Context(), entitlement.PlanMax)
	ctx = context.WithValue(ctx, requestcontext.InstallationExcludedProvidersContextKey{}, []string{providers.ProviderDeepInfra, providers.ProviderOpenRouter})
	req := httptest.NewRequestWithContext(ctx, http.MethodGet, "/v1/models", nil)
	rec := httptest.NewRecorder()

	require.NoError(t, svc.PassthroughToProvider(ctx, nil, rec, req))

	assert.Empty(t, modelIDs(rec.Body.Bytes()), "a provider the installation excluded cannot make its models discoverable")
}

func TestMaxDiscoveryDoesNotAdvertiseModelsOnlyWeaveCreditsCouldFund(t *testing.T) {
	svc := makeProxyService(router.Decision{}, map[string]providers.Client{providers.ProviderDeepInfra: &fakeProvider{}}).
		WithDeploymentKeyedProviders(map[string]struct{}{providers.ProviderDeepInfra: {}}).
		WithAvailableModels(map[string]struct{}{maxLing: {}})
	ctx := billing.WithWeaveCreditsDenied(entitlement.WithProductScope(t.Context(), entitlement.PlanMax))
	req := httptest.NewRequestWithContext(ctx, http.MethodGet, "/v1/models", nil)
	rec := httptest.NewRecorder()

	require.NoError(t, svc.PassthroughToProvider(ctx, nil, rec, req))

	assert.Equal(t, http.StatusOK, rec.Code)
	assert.Empty(t, modelIDs(rec.Body.Bytes()), "dispatch would refuse every turn here, so discovery must not list models")
}
