package proxy_test

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"

	"weave-os/router/internal/dispatch"
	"weave-os/router/internal/providers"
	"weave-os/router/internal/providers/anthropic"
	"weave-os/router/internal/providers/openaicompat"
	"weave-os/router/internal/proxy"
	"weave-os/router/internal/requestcontext"
	"weave-os/router/internal/router"
	"weave-os/router/internal/router/hmm"
	"weave-os/router/internal/translate"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/tidwall/gjson"
)

const anthropicMessageJSON = `{"id":"msg_1","type":"message","role":"assistant","model":"claude-opus-4-8","content":[{"type":"text","text":"hi"}],"stop_reason":"end_turn","usage":{"input_tokens":5,"output_tokens":1}}`

// chatBaselineFixture is the Messages OSS-outage fixture driven through the
// OpenAI-wire ingresses: the routed OSS model fails on both of its bindings
// and the caller asked for an Anthropic catalog model.
type chatBaselineFixture struct {
	mu              sync.Mutex
	fireworksCount  int
	openRouterCount int
	anthropicModels []string
	svc             *proxy.Service
	tel             *captureTelemetry
}

func newChatBaselineFixture(t *testing.T, decision router.Decision, anthropicHealthy bool) *chatBaselineFixture {
	t.Helper()
	f := &chatBaselineFixture{tel: newCaptureTelemetry()}
	fail503 := func(counter *int) http.HandlerFunc {
		return func(w http.ResponseWriter, _ *http.Request) {
			f.mu.Lock()
			*counter++
			f.mu.Unlock()
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(http.StatusServiceUnavailable)
			_, _ = w.Write([]byte(`{"error":{"message":"provider unavailable"}}`))
		}
	}
	fireworks := httptest.NewServer(fail503(&f.fireworksCount))
	t.Cleanup(fireworks.Close)
	openrouter := httptest.NewServer(fail503(&f.openRouterCount))
	t.Cleanup(openrouter.Close)
	anthropicUpstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		f.mu.Lock()
		f.anthropicModels = append(f.anthropicModels, gjson.GetBytes(body, "model").String())
		f.mu.Unlock()
		switch {
		case !anthropicHealthy:
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(http.StatusServiceUnavailable)
			_, _ = w.Write([]byte(`{"type":"error","error":{"type":"overloaded_error","message":"baseline down"}}`))
		case gjson.GetBytes(body, "stream").Bool():
			w.Header().Set("Content-Type", "text/event-stream")
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write([]byte(anthropicMessageSSE))
		default:
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write([]byte(anthropicMessageJSON))
		}
	}))
	t.Cleanup(anthropicUpstream.Close)

	f.svc = proxy.WithStrategyPorts(proxy.NewService(
		&fakeRouter{decision: decision},
		dispatch.NewClients(map[string]providers.Client{
			providers.ProviderFireworks:  openaicompat.NewClient("test-fw-key", fireworks.URL),
			providers.ProviderOpenRouter: openaicompat.NewClient("test-or-key", openrouter.URL),
			providers.ProviderAnthropic:  anthropic.NewClient("test-anthropic-key", anthropicUpstream.URL),
		}),
		nil, newFakePinStore(), false, providers.ProviderAnthropic, "claude-haiku-4-5", f.tel), hmm.ServingPorts()).
		WithDeploymentKeyedProviders(map[string]struct{}{
			providers.ProviderFireworks:  {},
			providers.ProviderOpenRouter: {},
			providers.ProviderAnthropic:  {},
		}).WithRetrySleep(noRetrySleep)
	return f
}

func (f *chatBaselineFixture) counts() (fireworks, openRouter int, anthropicModels []string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.fireworksCount, f.openRouterCount, append([]string(nil), f.anthropicModels...)
}

var ossRoutedDecision = router.Decision{Provider: providers.ProviderFireworks, Model: "deepseek/deepseek-v4-pro"}

func chatRequest(t *testing.T, path, body string) (*httptest.ResponseRecorder, *http.Request, []byte) {
	t.Helper()
	return httptest.NewRecorder(), httptest.NewRequestWithContext(t.Context(), http.MethodPost, path, strings.NewReader(body)), []byte(body)
}

// TestProxyOpenAIChat_OSSOutageFailsOverToBaselineAnthropic: the Chat
// Completions mirror of the Messages OSS-outage test. The client must get a
// chat.completion served on the model it asked for, not the OSS 503.
func TestProxyOpenAIChat_OSSOutageFailsOverToBaselineAnthropic(t *testing.T) {
	for _, stream := range []bool{false, true} {
		t.Run(map[bool]string{false: "json", true: "stream"}[stream], func(t *testing.T) {
			f := newChatBaselineFixture(t, ossRoutedDecision, true)
			body := `{"model":"claude-opus-4-8","stream":` + map[bool]string{false: "false", true: "true"}[stream] + `,"messages":[{"role":"user","content":"hi"}]}`
			rec, req, raw := chatRequest(t, "/v1/chat/completions", body)

			err := f.svc.ProxyOpenAIChatCompletion(authedCtx("11111111-1111-1111-1111-111111111111"), raw, rec, req)
			require.NoError(t, err, "the OSS outage must be rescued on the requested Anthropic model")

			fireworks, openRouter, anthropicModels := f.counts()
			assert.Equal(t, 1, fireworks, "Fireworks (primary OSS binding) tried once")
			assert.Equal(t, 1, openRouter, "OpenRouter (OSS fallback binding) tried once")
			assert.Equal(t, []string{"claude-opus-4-8"}, anthropicModels, "baseline failover dispatches the caller's model on Anthropic exactly once")
			assert.Equal(t, http.StatusOK, rec.Code)
			assert.Equal(t, providers.ProviderAnthropic, rec.Header().Get(requestcontext.HeaderRouterProvider), "served provider header reflects the baseline failover")
			assert.NotContains(t, rec.Body.String(), "provider unavailable", "the OSS upstream error must not reach the client")
			if stream {
				assert.Contains(t, rec.Body.String(), `"object":"chat.completion.chunk"`)
				assert.Contains(t, rec.Body.String(), "data: [DONE]", "client sees a complete Chat Completions stream")
				return
			}
			assert.Equal(t, "chat.completion", gjson.Get(rec.Body.String(), "object").String(), "client gets a Chat Completions body, got %s", rec.Body.String())
			assert.Equal(t, "hi", gjson.Get(rec.Body.String(), "choices.0.message.content").String())

			row := f.tel.firstRow(t)
			assert.Equal(t, "claude-opus-4-8", row.DecisionModel)
			assert.Equal(t, providers.ProviderAnthropic, row.DecisionProvider)
			require.NotNil(t, row.FailoverUsed)
			assert.True(t, *row.FailoverUsed, "the baseline served the turn")
		})
	}
}

// TestProxyOpenAIResponses_OSSOutageFailsOverToBaselineAnthropic: /v1/responses
// delegates into the Chat dispatch, so it inherits the baseline rescue and
// answers in the Responses shape.
func TestProxyOpenAIResponses_OSSOutageFailsOverToBaselineAnthropic(t *testing.T) {
	f := newChatBaselineFixture(t, ossRoutedDecision, true)
	rec, req, raw := chatRequest(t, "/v1/responses", `{"model":"claude-opus-4-8","input":"hi"}`)

	err := f.svc.ProxyOpenAIResponses(authedCtx("11111111-1111-1111-1111-111111111111"), raw, rec, req)
	require.NoError(t, err)

	_, _, anthropicModels := f.counts()
	assert.Equal(t, []string{"claude-opus-4-8"}, anthropicModels)
	assert.Equal(t, http.StatusOK, rec.Code)
	assert.Equal(t, "response", gjson.Get(rec.Body.String(), "object").String(), "client gets a Responses body, got %s", rec.Body.String())
	assert.Equal(t, "completed", gjson.Get(rec.Body.String(), "status").String())
}

// TestProxyOpenAIChat_FailedBaselineSurfacesOneErrorAndReportsAnthropic: when
// the baseline also fails, the client sees exactly one error, and telemetry
// pairs the baseline model with Anthropic and records the attempt.
func TestProxyOpenAIChat_FailedBaselineSurfacesOneErrorAndReportsAnthropic(t *testing.T) {
	f := newChatBaselineFixture(t, ossRoutedDecision, false)
	rec, req, raw := chatRequest(t, "/v1/chat/completions", `{"model":"claude-opus-4-8","messages":[{"role":"user","content":"hi"}]}`)

	err := f.svc.ProxyOpenAIChatCompletion(authedCtx("11111111-1111-1111-1111-111111111111"), raw, rec, req)
	require.Error(t, err)

	_, _, anthropicModels := f.counts()
	require.NotEmpty(t, anthropicModels, "the baseline is attempted")
	for _, model := range anthropicModels {
		assert.Equal(t, "claude-opus-4-8", model, "every baseline attempt, including same-binding retries, carries the caller's model")
	}
	assert.Equal(t, http.StatusServiceUnavailable, rec.Code)
	assert.Equal(t, 1, strings.Count(rec.Body.String(), `"error"`), "exactly one error envelope reaches the client, got %s", rec.Body.String())
	row := f.tel.firstRow(t)
	assert.Equal(t, "claude-opus-4-8", row.DecisionModel)
	assert.Equal(t, providers.ProviderAnthropic, row.DecisionProvider, "failed-baseline provider must match the baseline model, not the OSS primary")
	require.NotNil(t, row.FailoverAttempted)
	assert.True(t, *row.FailoverAttempted, "the baseline was dispatched even though it did not serve")
}

// TestProxyOpenAIChat_OSSOutageNoBaseline: the baseline rescue is only for a
// caller who asked for an Anthropic model the router moved off Anthropic.
func TestProxyOpenAIChat_OSSOutageNoBaseline(t *testing.T) {
	cases := []struct {
		name     string
		decision router.Decision
		model    string
		excluded bool
	}{
		{name: "requested model is the OSS model", decision: ossRoutedDecision, model: "deepseek/deepseek-v4-pro"},
		{name: "anthropic excluded", decision: ossRoutedDecision, model: "claude-opus-4-8", excluded: true},
		{name: "user-forced model", decision: router.Decision{Provider: ossRoutedDecision.Provider, Model: ossRoutedDecision.Model, Reason: translate.ReasonUserForceModel}, model: "claude-opus-4-8"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			f := newChatBaselineFixture(t, tc.decision, true)
			if tc.excluded {
				f.svc = f.svc.WithExcludedProvidersOverride([]string{providers.ProviderAnthropic})
			}
			rec, req, raw := chatRequest(t, "/v1/chat/completions", `{"model":"`+tc.model+`","messages":[{"role":"user","content":"hi"}]}`)

			err := f.svc.ProxyOpenAIChatCompletion(context.WithValue(context.Background(), requestcontext.InstallationIDContextKey{}, "11111111-1111-1111-1111-111111111111"), raw, rec, req)
			require.Error(t, err)

			_, _, anthropicModels := f.counts()
			assert.Empty(t, anthropicModels, "no baseline dispatch")
			assert.Equal(t, http.StatusServiceUnavailable, rec.Code, "the real upstream error surfaces")
			assert.Equal(t, 1, strings.Count(rec.Body.String(), `"error"`), "exactly one error envelope, got %s", rec.Body.String())
		})
	}
}
