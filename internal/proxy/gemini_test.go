package proxy_test

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"

	"weave-os/router/internal/auth"
	"weave-os/router/internal/credentials"
	"weave-os/router/internal/dispatch"
	"weave-os/router/internal/providers"
	"weave-os/router/internal/proxy"
	"weave-os/router/internal/requestcontext"
	"weave-os/router/internal/router"
	"weave-os/router/internal/router/hmm"
	"weave-os/router/internal/router/sessionpin"
	"weave-os/router/internal/subscriptions/entitlement"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/tidwall/gjson"
)

// Post-injection body shape: handler adds "model" and "stream" before calling.
const geminiInjectedBody = `{
	"model":"gemini-1.5-pro",
	"stream":false,
	"contents":[{"role":"user","parts":[{"text":"hello"}]}]
}`

func geminiExperimentContext(installationID string, arm auth.BlindExperimentArm) context.Context {
	ctx := authedCtx(installationID)
	ctx = context.WithValue(ctx, requestcontext.PolicyTrainingAllowedContextKey{}, true)
	ctx = context.WithValue(ctx, auth.UserIDContextKey{}, "router-user-1")
	return context.WithValue(ctx, auth.BlindExperimentContextKey{}, auth.BlindExperimentState{
		Active:              true,
		Arm:                 arm,
		AssignmentSource:    auth.BlindExperimentAssignmentAutomatic,
		CanonicalSubjectKey: "account-1",
	})
}

func TestProxyGeminiGenerateContent_RoutesToGoogleProvider(t *testing.T) {
	store := newFakePinStore()
	googleProv := &fakeProvider{}
	fr := &fakeRouter{decision: router.Decision{Provider: providers.ProviderGoogle, Model: "gemini-2.5-pro", Reason: "cluster"}}
	svc := proxy.WithStrategyPorts(proxy.NewService(
		fr,
		dispatch.NewClients(map[string]providers.Client{providers.ProviderGoogle: googleProv}),
		nil, store,
		false, providers.ProviderGoogle, "gemini-2.5-flash",
		nil), hmm.ServingPorts())

	ctx := context.WithValue(authedCtx("00000000-0000-0000-0000-000000000001"), credentials.ManagedSubscriptionEnrollmentUnavailableContextKey{}, true)
	rec := httptest.NewRecorder()
	httpReq := httptest.NewRequestWithContext(t.Context(), http.MethodPost, "/v1beta/models/gemini-1.5-pro:generateContent", strings.NewReader(""))
	require.NoError(t, svc.ProxyGeminiGenerateContent(ctx, []byte(geminiInjectedBody), rec, httpReq))

	assert.Equal(t, "gemini-2.5-pro", rec.Header().Get(requestcontext.HeaderRouterModel))
	assertContextHeaders(t, rec.Header())
	assert.Equal(t, providers.ProviderGoogle, rec.Header().Get(requestcontext.HeaderRouterProvider))
	require.Len(t, googleProv.proxyBodies, 1, "the upstream Google client must be invoked once")
	body := string(googleProv.proxyBodies[0])
	assert.NotContains(t, body, `"model"`,
		"model is encoded in the upstream URL, not the body")
	assert.NotContains(t, body, `"stream"`,
		"streaming is signalled via GeminiStreamHintHeader")
}

func TestProxyGeminiBillsAnthropicReportedFastSpeed(t *testing.T) {
	const model = "claude-opus-5"
	const reply = `{"id":"msg_fast","type":"message","role":"assistant","content":[{"type":"text","text":"answer"}],"stop_reason":"end_turn","usage":{"input_tokens":10000,"output_tokens":1000,"speed":"fast"}}`
	upstream := &fakeProvider{proxyResponse: func(w http.ResponseWriter) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(reply))
	}}
	repo := &capturingBillingRepo{}
	svc := abandonedBillingService(providers.ProviderAnthropic, model, upstream, repo).
		WithDeploymentKeyedProviders(map[string]struct{}{providers.ProviderAnthropic: {}})
	ctx := requestcontext.WithClientIdentity(proxyContextWithExternalID(t, "test-billing"), requestcontext.ClientIdentity{ClientApp: requestcontext.ClientAppAntigravity})
	rec := httptest.NewRecorder()
	req := httptest.NewRequestWithContext(t.Context(), http.MethodPost, "/v1beta/models/gemini-1.5-pro:generateContent", nil)
	require.NoError(t, svc.ProxyGeminiGenerateContent(ctx, []byte(geminiInjectedBody), rec, req))
	assert.Equal(t, "answer", gjson.Get(rec.Body.String(), "candidates.0.content.parts.0.text").Str)
	require.Len(t, upstream.proxyBodies, 1)
	assert.False(t, gjson.GetBytes(upstream.proxyBodies[0], "speed").Exists())
	debits := repo.recordedDebits()
	require.Len(t, debits, 1)
	assert.Equal(t, int64(-150_000), debits[0].DeltaUsdMicros)
	assert.Equal(t, "0.15", rec.Result().Header.Get(requestcontext.HeaderRouterCostUSD))
}

func TestProxyGeminiGenerateContent_RestrictsRoutingToGeminiFamily(t *testing.T) {
	store := newFakePinStore()
	googleProv := &fakeProvider{}
	fr := &fakeRouter{decision: router.Decision{Provider: providers.ProviderGoogle, Model: "gemini-2.5-pro", Reason: "cluster"}}
	svc := proxy.WithStrategyPorts(proxy.NewService(
		fr,
		dispatch.NewClients(map[string]providers.Client{
			providers.ProviderAnthropic: &fakeProvider{},
			providers.ProviderGoogle:    googleProv,
		}),
		nil, store,
		false, providers.ProviderGoogle, "gemini-2.5-flash",
		nil), hmm.ServingPorts())

	rec := httptest.NewRecorder()
	req := httptest.NewRequestWithContext(t.Context(), http.MethodPost, "/v1beta/models/gemini-1.5-pro:generateContent", strings.NewReader(""))
	require.NoError(t, svc.ProxyGeminiGenerateContent(authedCtx("00000000-0000-0000-0000-000000000001"), []byte(geminiInjectedBody), rec, req))

	require.NotNil(t, fr.capturedReq)
	assert.Equal(t, map[string]struct{}{providers.ProviderGoogle: {}}, fr.capturedReq.EnabledProviders)
}

func TestAntigravityGeminiCachedContextRequiresNativeDispatch(t *testing.T) {
	const cache = "cachedContents/test-context"
	for _, tc := range []struct {
		name, field, value string
		mode               proxy.TranslationCompatibilityMode
	}{
		{"enforce", "cachedContent", `"` + cache + `"`, proxy.TranslationCompatibilityEnforce},
		{"shadow", "cachedContent", `"` + cache + `"`, proxy.TranslationCompatibilityShadow},
		{"off with snake case", "cached_content", `"` + cache + `"`, proxy.TranslationCompatibilityOff},
		{"malformed goes to native validation", "cachedContent", `false`, proxy.TranslationCompatibilityEnforce},
	} {
		t.Run(tc.name, func(t *testing.T) {
			body := []byte(`{"` + tc.field + `":` + tc.value + `,` + geminiInjectedBody[1:])
			ctx := requestcontext.WithClientIdentity(authedCtx("00000000-0000-0000-0000-000000000001"), requestcontext.ClientIdentity{ClientApp: requestcontext.ClientAppAntigravity})
			req := httptest.NewRequestWithContext(ctx, http.MethodPost, "/v1beta/models/gemini-2.5-pro:generateContent", nil)
			google, other := &fakeProvider{}, &fakeProvider{}
			fr := &fakeRouter{decision: router.Decision{Provider: providers.ProviderGoogle, Model: "gemini-2.5-pro", Reason: "cluster"}}
			clients := map[string]providers.Client{providers.ProviderGoogle: google, providers.ProviderAnthropic: other}
			svc := proxy.WithStrategyPorts(proxy.NewService(fr, dispatch.NewClients(clients),
				nil, newFakePinStore(), false, providers.ProviderGoogle, "gemini-2.5-flash", nil), hmm.ServingPorts()).
				WithTranslationCompatibilityMode(tc.mode)
			require.NoError(t, svc.ProxyGeminiGenerateContent(ctx, body, httptest.NewRecorder(), req))
			require.Len(t, google.proxyBodies, 1)
			assert.Equal(t, tc.value, gjson.GetBytes(google.proxyBodies[0], tc.field).Raw)
			require.NotNil(t, fr.capturedReq)
			assert.Equal(t, map[string]struct{}{providers.ProviderGoogle: {}}, fr.capturedReq.EnabledProviders)
		})
	}
}

func TestAntigravityGeminiCachedContextWithoutGoogleDoesNotDispatch(t *testing.T) {
	const body = `{"model":"gemini-2.5-pro","cachedContent":"cachedContents/test-context","contents":[{"role":"user","parts":[{"text":"summarize the cached document"}]}]}`
	ctx := requestcontext.WithClientIdentity(authedCtx("00000000-0000-0000-0000-000000000001"), requestcontext.ClientIdentity{ClientApp: requestcontext.ClientAppAntigravity})
	req := httptest.NewRequestWithContext(ctx, http.MethodPost, "/v1beta/models/gemini-2.5-pro:generateContent", nil)
	other := &fakeProvider{}
	svc := makeProxyService(router.Decision{Provider: providers.ProviderAnthropic, Model: "claude-haiku-4-5", Reason: "cluster"},
		map[string]providers.Client{providers.ProviderAnthropic: other}).
		WithTranslationCompatibilityMode(proxy.TranslationCompatibilityOff).
		WithDeploymentKeyedProviders(map[string]struct{}{providers.ProviderAnthropic: {}})
	err := svc.ProxyGeminiGenerateContent(ctx, []byte(body), httptest.NewRecorder(), req)
	require.ErrorIs(t, err, proxy.ErrTranslationCompatibleProviderUnavailable)
	assert.Empty(t, other.proxyBodies)
}

func TestAntigravityGeminiCachedContextDisablesCrossFormatFallback(t *testing.T) {
	for _, tc := range []struct {
		name, cacheField string
	}{
		{"ordinary request", ""},
		{"cached request", `"cachedContent":"cachedContents/test-context",`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			const turn = `"model":"gemini-2.5-pro","contents":[{"role":"user","parts":[{"text":"continue"}]}]}`
			body := []byte(`{` + tc.cacheField + turn)
			ctx := requestcontext.WithClientIdentity(authedCtx("00000000-0000-0000-0000-000000000001"), requestcontext.ClientIdentity{ClientApp: requestcontext.ClientAppAntigravity})
			req := httptest.NewRequestWithContext(ctx, http.MethodPost, "/v1beta/models/gemini-2.5-pro:generateContent", nil)
			upstreamErr := &providers.UpstreamErrorResponse{
				Status: http.StatusServiceUnavailable,
				Body:   []byte(`{"error":{"message":"native provider temporarily unavailable"}}`),
			}
			google := &fakeProvider{proxyErr: upstreamErr}
			other := &fakeProvider{proxyResponse: func(w http.ResponseWriter) {
				_, _ = w.Write([]byte(`{"choices":[{"message":{"role":"assistant","content":"fallback answer"},"finish_reason":"stop"}]}`))
			}}
			svc := makeProxyService(router.Decision{Provider: providers.ProviderGoogle, Model: "gemini-2.5-pro", Reason: "cluster"},
				map[string]providers.Client{providers.ProviderGoogle: google, providers.ProviderConcentrate: other}).
				WithRetrySleep(noRetrySleep).
				WithDeploymentKeyedProviders(map[string]struct{}{providers.ProviderGoogle: {}, providers.ProviderConcentrate: {}})
			rec := httptest.NewRecorder()
			err := svc.ProxyGeminiGenerateContent(ctx, body, rec, req)
			require.NotEmpty(t, google.proxyBodies)
			if tc.cacheField == "" {
				require.NoError(t, err)
				assert.Equal(t, "fallback answer", gjson.Get(rec.Body.String(), "candidates.0.content.parts.0.text").String())
			} else {
				require.ErrorIs(t, err, upstreamErr)
				assert.Equal(t, http.StatusServiceUnavailable, rec.Code)
				assert.Empty(t, other.proxyBodies)
			}
		})
	}
}

func TestProxyGeminiGenerateContent_CrossFormatReturnsSentinel(t *testing.T) {
	store := newFakePinStore()
	// Cross-format from a Gemini envelope is deferred; handler maps to HTTP 501.
	fr := &fakeRouter{decision: router.Decision{Provider: providers.ProviderAnthropic, Model: "claude-haiku-4-5", Reason: "cluster"}}
	svc := proxy.WithStrategyPorts(proxy.NewService(
		fr,
		dispatch.NewClients(map[string]providers.Client{
			providers.ProviderAnthropic: &fakeProvider{},
			providers.ProviderGoogle:    &fakeProvider{},
		}),
		nil, store,
		false, providers.ProviderGoogle, "gemini-2.5-flash",
		nil), hmm.ServingPorts())

	ctx := authedCtx("00000000-0000-0000-0000-000000000001")
	rec := httptest.NewRecorder()
	httpReq := httptest.NewRequestWithContext(t.Context(), http.MethodPost, "/v1beta/models/gemini-1.5-pro:generateContent", strings.NewReader(""))
	err := svc.ProxyGeminiGenerateContent(ctx, []byte(geminiInjectedBody), rec, httpReq)

	require.Error(t, err)
	assert.ErrorIs(t, err, proxy.ErrGeminiCrossFormatUnsupported)
}

func TestProxyGeminiGenerateContent_DelaysMarkerUntilFirstUpstreamEvent(t *testing.T) {
	store := newFakePinStore()
	googleProv := &fakeProvider{proxyResponse: func(w http.ResponseWriter) {
		w.Header().Set("Content-Type", "text/event-stream")
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte("data: {\"candidates\":[{\"content\":{\"parts\":[{\"text\":\"upstream\"}]}}]}\n\n"))
	}}
	svc := proxy.WithStrategyPorts(proxy.NewService(
		&fakeRouter{decision: router.Decision{Provider: providers.ProviderGoogle, Model: "gemini-2.5-pro", Reason: "cluster"}},
		dispatch.NewClients(map[string]providers.Client{providers.ProviderGoogle: googleProv}),
		nil, store, false, providers.ProviderGoogle, "gemini-2.5-flash", nil), hmm.ServingPorts()).
		WithRetrySleep(noRetrySleep)
	rec := httptest.NewRecorder()
	body := strings.Replace(geminiInjectedBody, `"stream":false`, `"stream":true`, 1)
	req := httptest.NewRequestWithContext(t.Context(), http.MethodPost, "/v1beta/models/gemini-1.5-pro:streamGenerateContent", nil)
	req.Header.Set("User-Agent", "gemini-cli/0.1.0")
	require.NoError(t, svc.ProxyGeminiGenerateContent(authedCtx("00000000-0000-0000-0000-000000000001"), []byte(body), rec, req))

	markerAt := strings.Index(rec.Body.String(), "Weave Router")
	upstreamAt := strings.Index(rec.Body.String(), "upstream")
	assert.GreaterOrEqual(t, markerAt, 0)
	assert.GreaterOrEqual(t, upstreamAt, 0)
	assert.Less(t, markerAt, upstreamAt, "the first committed upstream event releases the marker")
}

func TestProxyGeminiGenerateContent_NoticeDeliveryHonoursAttemptCancellation(t *testing.T) {
	ctx, cancel := context.WithCancel(authedCtx("00000000-0000-0000-0000-000000000001"))
	defer cancel()
	googleProv := &fakeProvider{proxyResponse: func(w http.ResponseWriter) {
		cancel()
		w.Header().Set("Content-Type", "text/event-stream")
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte("data: {\"candidates\":[{\"content\":{\"parts\":[{\"text\":\"after-cancel\"}]}}]}\n\n"))
	}}
	svc := proxy.WithStrategyPorts(proxy.NewService(
		&fakeRouter{decision: router.Decision{Provider: providers.ProviderGoogle, Model: "gemini-2.5-pro", Reason: "cluster"}},
		dispatch.NewClients(map[string]providers.Client{providers.ProviderGoogle: googleProv}),
		nil, newFakePinStore(), false, providers.ProviderGoogle, "gemini-2.5-flash", nil), hmm.ServingPorts()).
		WithRetrySleep(noRetrySleep)
	rec := httptest.NewRecorder()
	body := strings.Replace(geminiInjectedBody, `"stream":false`, `"stream":true`, 1)
	err := svc.ProxyGeminiGenerateContent(ctx, []byte(body), rec,
		httptest.NewRequestWithContext(ctx, http.MethodPost, "/v1beta/models/gemini-1.5-pro:streamGenerateContent", nil))

	require.ErrorIs(t, err, context.Canceled)
	assert.NotContains(t, rec.Body.String(), "after-cancel", "a canceled attempt must not keep relaying upstream output")
}

func TestProxyGeminiGenerateContent_RetriesBuffered429WithoutMarkerLeak(t *testing.T) {
	store := newFakePinStore()
	googleProv := &fakeProvider{proxyErr: &providers.UpstreamErrorResponse{
		Status: http.StatusTooManyRequests,
		Body:   []byte(`{"error":{"message":"retry later"}}`),
	}}
	svc := proxy.WithStrategyPorts(proxy.NewService(
		&fakeRouter{decision: router.Decision{Provider: providers.ProviderGoogle, Model: "gemini-2.5-pro", Reason: "cluster"}},
		dispatch.NewClients(map[string]providers.Client{providers.ProviderGoogle: googleProv}),
		nil, store, false, providers.ProviderGoogle, "gemini-2.5-flash", nil), hmm.ServingPorts()).
		WithRetrySleep(noRetrySleep)
	rec := httptest.NewRecorder()
	body := strings.Replace(geminiInjectedBody, `"stream":false`, `"stream":true`, 1)
	err := svc.ProxyGeminiGenerateContent(authedCtx("00000000-0000-0000-0000-000000000001"), []byte(body), rec,
		httptest.NewRequestWithContext(t.Context(), http.MethodPost, "/v1beta/models/gemini-1.5-pro:streamGenerateContent", nil))
	require.Error(t, err)
	assert.Len(t, googleProv.proxyBodies, 3, "single-provider 429 retries are bounded")
	assert.NotContains(t, rec.Body.String(), "Weave Router", "a retryable upstream failure must not commit the marker")
	assert.Contains(t, rec.Body.String(), "retry later")
}

func TestProxyGeminiGenerateContent_DemotesUnrescuedResponseHeaderTimeout(t *testing.T) {
	store := newFakePinStore()
	googleProvider := &fakeProvider{proxyErr: &url.Error{
		Op:  "Post",
		URL: "https://upstream.example/v1beta/models/gemini-1.5-pro:generateContent",
		Err: errors.Join(errors.New("net/http: timeout awaiting response headers"), context.DeadlineExceeded),
	}}
	svc := proxy.WithStrategyPorts(proxy.NewService(
		&fakeRouter{decision: router.Decision{Provider: providers.ProviderGoogle, Model: "gemini-1.5-pro", Reason: "cluster"}},
		dispatch.NewClients(map[string]providers.Client{providers.ProviderGoogle: googleProvider}),
		nil, store, false, providers.ProviderGoogle, "gemini-2.5-flash", nil), hmm.ServingPorts()).
		WithRetrySleep(noRetrySleep).WithRescuedFailureArmDemotion(true)
	recorder := httptest.NewRecorder()
	body := strings.Replace(geminiInjectedBody, `"stream":false`, `"stream":true`, 1)
	err := svc.ProxyGeminiGenerateContent(authedCtx("00000000-0000-0000-0000-000000000001"), []byte(body), recorder,
		httptest.NewRequestWithContext(t.Context(), http.MethodPost, "/v1beta/models/gemini-1.5-pro:streamGenerateContent", nil))

	require.Error(t, err)
	require.Len(t, store.demotions, 2)
	for _, demotion := range store.demotions {
		assert.Equal(t, "gemini-1.5-pro", demotion.Model)
		assert.Equal(t, sessionpin.DemotionReasonResponseHeaderTimeout, demotion.Reason)
	}
}

func TestProxyGeminiGenerateContent_DemotesUnrescuedWatchdogStall(t *testing.T) {
	store := newFakePinStore()
	googleProvider := &fakeProvider{proxyErr: providers.ErrUpstreamOutputStall}
	svc := proxy.WithStrategyPorts(proxy.NewService(
		&fakeRouter{decision: router.Decision{Provider: providers.ProviderGoogle, Model: "gemini-1.5-pro", Reason: "cluster"}},
		dispatch.NewClients(map[string]providers.Client{providers.ProviderGoogle: googleProvider}),
		nil, store, false, providers.ProviderGoogle, "gemini-2.5-flash", nil), hmm.ServingPorts()).
		WithRetrySleep(noRetrySleep).WithRescuedFailureArmDemotion(true)
	recorder := httptest.NewRecorder()
	body := strings.Replace(geminiInjectedBody, `"stream":false`, `"stream":true`, 1)
	err := svc.ProxyGeminiGenerateContent(authedCtx("00000000-0000-0000-0000-000000000001"), []byte(body), recorder,
		httptest.NewRequestWithContext(t.Context(), http.MethodPost, "/v1beta/models/gemini-1.5-pro:streamGenerateContent", nil))

	require.ErrorIs(t, err, providers.ErrUpstreamOutputStall)
	require.Len(t, store.demotions, 2)
	for _, demotion := range store.demotions {
		assert.Equal(t, "gemini-1.5-pro", demotion.Model)
		assert.Equal(t, sessionpin.DemotionReasonUnrescuedStall, demotion.Reason)
	}
}

// Under transient_rate_limit the Gemini path paces same-binding retries like
// Messages does: a Retry-After above the cap ends them after the first attempt.
func TestProxyGeminiGenerateContent_TransientRateLimitHonoursRetryAfterCap(t *testing.T) {
	store := newFakePinStore()
	googleProv := &fakeProvider{proxyErr: &providers.UpstreamErrorResponse{
		Status:  http.StatusTooManyRequests,
		Headers: http.Header{"Retry-After": []string{"30"}},
		Body:    []byte(`{"error":{"message":"retry later"}}`),
	}}
	svc := proxy.WithStrategyPorts(proxy.NewService(
		&fakeRouter{decision: router.Decision{Provider: providers.ProviderGoogle, Model: "gemini-2.5-pro", Reason: "cluster"}},
		dispatch.NewClients(map[string]providers.Client{providers.ProviderGoogle: googleProv}),
		nil, store, false, providers.ProviderGoogle, "gemini-2.5-flash", nil), hmm.ServingPorts()).
		WithRetrySleep(noRetrySleep).WithTransientRateLimit(true, 45)
	rec := httptest.NewRecorder()
	err := svc.ProxyGeminiGenerateContent(authedCtx("00000000-0000-0000-0000-000000000001"), []byte(geminiInjectedBody), rec,
		httptest.NewRequestWithContext(t.Context(), http.MethodPost, "/v1beta/models/gemini-1.5-pro:generateContent", nil))
	require.Error(t, err)
	assert.Len(t, googleProv.proxyBodies, 1, "a Retry-After above the cap skips further same-binding attempts")
}

func TestProxyGeminiGenerateContent_PersistsPassthroughExperimentTelemetry(t *testing.T) {
	const installationID = "22222222-2222-2222-2222-222222222222"
	routerSpy := &fakeRouter{err: errors.New("scorer must not run for passthrough arm")}
	googleProvider := &fakeProvider{proxyResponse: func(w http.ResponseWriter) {
		_, _ = w.Write([]byte(`{"candidates":[{"content":{"parts":[{"text":"ok"}]},"finishReason":"STOP"}],"usageMetadata":{"promptTokenCount":1200,"candidatesTokenCount":4,"totalTokenCount":1204,"cachedContentTokenCount":1024}}`))
	}}
	telemetry := newCaptureTelemetry()
	service := proxy.WithStrategyPorts(proxy.NewService(
		routerSpy,
		dispatch.NewClients(map[string]providers.Client{providers.ProviderGoogle: googleProvider}),
		nil, newFakePinStore(), false,
		providers.ProviderGoogle, "gemini-2.5-flash", telemetry), hmm.ServingPorts())

	body := strings.Replace(geminiInjectedBody, "gemini-1.5-pro", "gemini-2.5-pro", 1)
	recorder := httptest.NewRecorder()
	request := httptest.NewRequestWithContext(t.Context(), http.MethodPost, "/v1beta/models/gemini-2.5-pro:generateContent", nil)

	require.NoError(t, service.ProxyGeminiGenerateContent(
		geminiExperimentContext(installationID, auth.BlindExperimentArmPassthrough),
		[]byte(body), recorder, request,
	))

	row := telemetry.firstRow(t)
	assert.Zero(t, routerSpy.routeCalls)
	assert.Equal(t, installationID, row.InstallationID)
	assert.Equal(t, "key-1", row.APIKeyID)
	assert.Equal(t, "gemini-2.5-pro", row.RequestedModel)
	assert.Equal(t, "gemini-2.5-pro", row.DecisionModel)
	assert.Equal(t, providers.ProviderGoogle, row.DecisionProvider)
	assert.Equal(t, "cluster_argmax", row.DecisionReason)
	assert.Equal(t, auth.BlindExperimentArmPassthrough, row.BlindExperimentArm)
	assert.Equal(t, auth.BlindExperimentAssignmentAutomatic, row.BlindExperimentAssignmentSource)
	assert.Equal(t, "account-1", row.BlindExperimentSubjectKey)
	assert.False(t, row.TrainingAllowed)
	assert.Equal(t, int32(1200), row.InputTokens)
	assert.Equal(t, int32(4), row.OutputTokens)
	require.NotNil(t, row.CacheReadTokens)
	assert.Equal(t, int32(1024), *row.CacheReadTokens)
	assert.Equal(t, int32(http.StatusOK), row.UpstreamStatusCode, "successful rows carry actual successful HTTP status")
	assert.Positive(t, row.ActualInputCostUSD)
	assert.Positive(t, row.ActualOutputCostUSD)
}

func TestProxyGeminiGenerateContent_PersistsSubscriberTelemetry(t *testing.T) {
	tests := []struct {
		name string
		ctx  func(context.Context) context.Context
		want entitlement.CapacitySource
	}{
		{
			name: "included",
			ctx: func(ctx context.Context) context.Context {
				return entitlement.WithCoverage(ctx, entitlement.Coverage{
					EntitlementVersion: 17,
					Plan:               entitlement.PlanMax,
				})
			},
			want: entitlement.CapacitySourceIncludedRouter,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			googleProvider := &fakeProvider{proxyResponse: func(w http.ResponseWriter) {
				_, _ = w.Write([]byte(`{"candidates":[{"content":{"parts":[{"text":"ok"}]},"finishReason":"STOP"}],"usageMetadata":{"promptTokenCount":1200,"candidatesTokenCount":4,"totalTokenCount":1204}}`))
			}}
			telemetry := newCaptureTelemetry()
			service := proxy.WithStrategyPorts(proxy.NewService(
				&fakeRouter{decision: router.Decision{Provider: providers.ProviderGoogle, Model: "gemini-2.5-pro", Reason: "cluster"}},
				dispatch.NewClients(map[string]providers.Client{providers.ProviderGoogle: googleProvider}),
				nil, newFakePinStore(), false,
				providers.ProviderGoogle, "gemini-2.5-flash", telemetry), hmm.ServingPorts())

			ctx := tt.ctx(authedCtx("44444444-4444-4444-4444-444444444444"))
			recorder := httptest.NewRecorder()
			request := httptest.NewRequestWithContext(t.Context(), http.MethodPost, "/v1beta/models/gemini-1.5-pro:generateContent", nil)

			require.NoError(t, service.ProxyGeminiGenerateContent(ctx, []byte(geminiInjectedBody), recorder, request))

			row := telemetry.firstRow(t)
			assert.Equal(t, string(tt.want), row.CapacitySource)
			require.NotNil(t, row.RetailUsageMicros)
			require.NotNil(t, row.SettlementFailed)
			assert.False(t, *row.SettlementFailed)
			if tt.want == entitlement.CapacitySourceIncludedRouter {
				require.NotNil(t, row.IncludedUsageMicros)
				assert.Equal(t, int64(17), *row.EntitlementVersion)
			} else {
				require.NotNil(t, row.PrepaidUsageMicros)
			}
		})
	}
}

func TestProxyGeminiGenerateContent_PersistsExperimentUpstreamError(t *testing.T) {
	const installationID = "33333333-3333-3333-3333-333333333333"
	googleProvider := &fakeProvider{proxyErr: &providers.UpstreamErrorResponse{
		Status: http.StatusBadRequest,
		Body:   []byte(`{"error":{"message":"invalid request"}}`),
	}}
	telemetry := newCaptureTelemetry()
	service := proxy.WithStrategyPorts(proxy.NewService(
		&fakeRouter{decision: router.Decision{Provider: providers.ProviderGoogle, Model: "gemini-2.5-pro", Reason: "cluster"}},
		dispatch.NewClients(map[string]providers.Client{providers.ProviderGoogle: googleProvider}),
		nil, newFakePinStore(), false,
		providers.ProviderGoogle, "gemini-2.5-flash", telemetry), hmm.ServingPorts())

	recorder := httptest.NewRecorder()
	request := httptest.NewRequestWithContext(t.Context(), http.MethodPost, "/v1beta/models/gemini-1.5-pro:generateContent", nil)

	err := service.ProxyGeminiGenerateContent(
		geminiExperimentContext(installationID, auth.BlindExperimentArmRouterOn),
		[]byte(geminiInjectedBody), recorder, request,
	)

	require.Error(t, err)
	row := telemetry.firstRow(t)
	assert.Equal(t, auth.BlindExperimentArmRouterOn, row.BlindExperimentArm)
	assert.Equal(t, auth.BlindExperimentAssignmentAutomatic, row.BlindExperimentAssignmentSource)
	assert.Equal(t, "account-1", row.BlindExperimentSubjectKey)
	assert.True(t, row.TrainingAllowed)
	assert.Equal(t, "gemini-1.5-pro", row.RequestedModel)
	assert.Equal(t, "gemini-2.5-pro", row.DecisionModel)
	assert.Equal(t, providers.ProviderGoogle, row.DecisionProvider)
	assert.Equal(t, int32(http.StatusBadRequest), row.UpstreamStatusCode)
	assert.Zero(t, row.InputTokens)
	assert.Zero(t, row.OutputTokens)
	assert.Len(t, googleProvider.proxyBodies, 1, "a non-retryable upstream error must not be retried")
}

func TestProxyGeminiGenerateContent_SubscriptionFundedCallerKeepsItsModelInTheControlArm(t *testing.T) {
	serve := func(t *testing.T, subscriptionToken string) (*captureTelemetry, error) {
		t.Helper()
		googleProvider := &fakeProvider{proxyResponse: func(w http.ResponseWriter) {
			_, _ = w.Write([]byte(`{"candidates":[{"content":{"parts":[{"text":"ok"}]},"finishReason":"STOP"}],"usageMetadata":{"promptTokenCount":10,"candidatesTokenCount":2,"totalTokenCount":12}}`))
		}}
		telemetry := newCaptureTelemetry()
		service := proxy.WithStrategyPorts(proxy.NewService(
			&fakeRouter{err: errors.New("scorer must not run for passthrough arm")},
			dispatch.NewClients(map[string]providers.Client{providers.ProviderGoogle: googleProvider}),
			nil, newFakePinStore(), false,
			providers.ProviderGoogle, "gemini-2.5-flash", telemetry), hmm.ServingPorts())

		ctx := geminiExperimentContext("55555555-5555-5555-5555-555555555555", auth.BlindExperimentArmPassthrough)
		state, _ := auth.BlindExperimentFrom(ctx)
		state.ControlModel = "gemini-2.5-flash"
		ctx = context.WithValue(ctx, auth.BlindExperimentContextKey{}, state)
		if subscriptionToken != "" {
			ctx = context.WithValue(ctx, credentials.AnthropicSubscriptionContextKey{}, subscriptionToken)
		}
		body := strings.Replace(geminiInjectedBody, "gemini-1.5-pro", "weave-auto", 1)
		request := httptest.NewRequestWithContext(t.Context(), http.MethodPost, "/v1beta/models/weave-auto:generateContent", nil)
		return telemetry, service.ProxyGeminiGenerateContent(ctx, []byte(body), httptest.NewRecorder(), request)
	}

	telemetry, err := serve(t, "")
	require.NoError(t, err)
	assert.Equal(t, "gemini-2.5-flash", telemetry.firstRow(t).DecisionModel, "without caller-paid funding the control arm serves the control model")

	_, err = serve(t, "sk-ant-oat01-synthetic-subscription-token")
	var unknown *proxy.PassthroughModelUnknownError
	require.ErrorAs(t, err, &unknown, "a caller paying with its own subscription keeps weave-auto and is never moved to the control model on the Gemini entrypoint")
}
