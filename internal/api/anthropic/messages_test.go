package anthropic_test

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	anthropicapi "weave-os/router/internal/api/anthropic"
	"weave-os/router/internal/auth"
	"weave-os/router/internal/dispatch"
	"weave-os/router/internal/flags"
	"weave-os/router/internal/ingress"
	"weave-os/router/internal/providers"
	"weave-os/router/internal/proxy"
	"weave-os/router/internal/requestcontext"
	"weave-os/router/internal/router"
	"weave-os/router/internal/router/hmm"
	"weave-os/router/internal/router/policy"

	"github.com/gin-gonic/gin"
	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// fakeRouter lets tests control exactly what routing decision (or error) the
// proxy.Service's scorer step returns, without needing a real cluster router.
// `got` records the last router.Request the Service forwarded, for tests that
// need to assert field-level forwarding (e.g. InstallationID handling).
type fakeRouter struct {
	decision router.Decision
	err      error
	got      *router.Request
}

type fakeRoutePreviewer struct {
	result policy.PreviewResult
	got    *router.Request
}

type countingUserRepository struct {
	upserts int
}

func (r *countingUserRepository) UpsertByEmail(context.Context, auth.UpsertUserParams) (*auth.User, error) {
	r.upserts++
	return &auth.User{ID: "unexpected"}, nil
}

func (r *countingUserRepository) UpsertByAccountUUID(context.Context, auth.UpsertUserByAccountUUIDParams) (*auth.User, error) {
	r.upserts++
	return &auth.User{ID: "unexpected"}, nil
}

func (r *countingUserRepository) UpsertByCredentialSubject(context.Context, auth.UpsertUserByCredentialSubjectParams) (*auth.User, error) {
	r.upserts++
	return &auth.User{ID: "unexpected"}, nil
}

func (r *countingUserRepository) UpsertByUnidentifiedKey(context.Context, auth.UpsertUserByUnidentifiedKeyParams) (*auth.User, error) {
	r.upserts++
	return &auth.User{ID: "unexpected"}, nil
}

func (*countingUserRepository) Get(context.Context, string) (*auth.User, error) {
	return nil, nil
}

func (*countingUserRepository) ListForInstallation(context.Context, string) ([]*auth.User, error) {
	return nil, nil
}

func (f *fakeRoutePreviewer) Route(context.Context, router.Request) (router.Decision, error) {
	return router.Decision{}, errors.New("serving route must not run")
}

func (f *fakeRoutePreviewer) PreviewRoute(_ context.Context, req router.Request) (policy.PreviewResult, error) {
	f.got = &req
	return f.result, nil
}

func (f *fakeRouter) Route(_ context.Context, req router.Request) (router.Decision, error) {
	if f.got != nil {
		*f.got = req
	}
	return f.decision, f.err
}

// fakeProviderClient is a minimal providers.Client double: Proxy/Passthrough
// return whatever the test wants, optionally writing a response first.
type fakeProviderClient struct {
	called                 bool
	proxyErr               error
	proxyStatus            int
	proxyBody              string
	flushProxyBody         bool
	propagateProxyWriteErr bool
	passthroughErr         error
}

func (f *fakeProviderClient) Proxy(_ context.Context, _ router.Decision, _ providers.PreparedRequest, w http.ResponseWriter, _ *http.Request) error {
	f.called = true
	if f.proxyErr != nil {
		return f.proxyErr
	}
	status := f.proxyStatus
	if status == 0 {
		status = http.StatusOK
	}
	w.WriteHeader(status)
	_, writeErr := w.Write([]byte(f.proxyBody))
	if f.flushProxyBody {
		if flusher, ok := w.(http.Flusher); ok {
			flusher.Flush()
		}
	}
	if f.propagateProxyWriteErr {
		return writeErr
	}
	return nil
}

func (f *fakeProviderClient) Passthrough(_ context.Context, _ providers.PreparedRequest, w http.ResponseWriter, _ *http.Request) error {
	f.called = true
	if f.passthroughErr != nil {
		return f.passthroughErr
	}
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write([]byte(f.proxyBody))
	return nil
}

// max_tokens > 256 so DetectFromEnvelope treats this as a MainLoop turn, not a probe/classifier.
const validAnthropicBody = `{"model":"claude-sonnet-4-5","messages":[{"role":"user","content":"hi"}],"max_tokens":4096}`

// newTestService wires a proxy.Service with a fake router and optional fake provider, no real I/O.
func newTestService(r router.Router, clientName string, client providers.Client) *proxy.Service {
	providerMap := map[string]providers.Client{}
	if clientName != "" && client != nil {
		providerMap[clientName] = client
	}
	return proxy.WithStrategyPorts(proxy.NewService(r, dispatch.NewClients(providerMap), nil, nil, false, "", "", nil), hmm.ServingPorts())
}

func errorEnvelope(t *testing.T, body []byte) map[string]any {
	t.Helper()
	var got map[string]any
	require.NoError(t, json.Unmarshal(body, &got))
	assert.Equal(t, "error", got["type"])
	errObj, ok := got["error"].(map[string]any)
	require.True(t, ok, "expected error envelope to carry an \"error\" object")
	return errObj
}

func messagesEngine(svc *proxy.Service) *gin.Engine {
	gin.SetMode(gin.TestMode)
	engine := gin.New()
	engine.POST("/v1/messages", anthropicapi.MessagesHandler(svc, nil, errorVocabulary))
	return engine
}

func postMessages(ctx context.Context, engine *gin.Engine, body []byte) *httptest.ResponseRecorder {
	rec := httptest.NewRecorder()
	engine.ServeHTTP(rec, httptest.NewRequestWithContext(ctx, http.MethodPost, "/v1/messages", bytes.NewReader(body)))
	return rec
}

func TestMessagesHandler_RequestTooLarge(t *testing.T) {
	svc := newTestService(&fakeRouter{}, "", nil)
	engine := messagesEngine(svc)

	oversized := bytes.Repeat([]byte("a"), requestcontext.MaxRequestBodyBytes+1)
	rec := postMessages(t.Context(), engine, oversized)

	require.Equal(t, http.StatusRequestEntityTooLarge, rec.Code)
	errObj := errorEnvelope(t, rec.Body.Bytes())
	assert.Equal(t, "invalid_request_error", errObj["type"])
}

// Bodies over the old 10 MB cap but under Anthropic's 32 MB limit must not be rejected.
func TestMessagesHandler_BodyOverLegacyTenMegabyteCapIsAccepted(t *testing.T) {
	svc := newTestService(&fakeRouter{}, "", nil)
	engine := messagesEngine(svc)

	padding := bytes.Repeat([]byte("a"), 12*1024*1024)
	body, err := json.Marshal(map[string]any{
		"model":    "claude-fable-5",
		"messages": []map[string]string{{"role": "user", "content": string(padding)}},
	})
	require.NoError(t, err)

	rec := postMessages(t.Context(), engine, body)

	assert.NotEqual(t, http.StatusRequestEntityTooLarge, rec.Code)
}

func TestMessagesHandler_MalformedBodyReturns400(t *testing.T) {
	svc := newTestService(&fakeRouter{}, "", nil)
	engine := messagesEngine(svc)

	// A JSON array is valid JSON but not a JSON object, so ParseAnthropic
	// returns translate.ErrNotJSONObject.
	rec := postMessages(t.Context(), engine, []byte(`[]`))

	require.Equal(t, http.StatusBadRequest, rec.Code)
	errObj := errorEnvelope(t, rec.Body.Bytes())
	assert.Equal(t, "invalid_request_error", errObj["type"])
}

func TestMessagesHandler_DeepNestingAndDuplicateKeysReturn400(t *testing.T) {
	provider := &fakeProviderClient{}
	svc := newTestService(&fakeRouter{
		decision: router.Decision{Provider: "anthropic", Model: "claude-haiku-4-5"},
	}, "anthropic", provider)
	engine := messagesEngine(svc)

	deepBody := []byte(`{"model":"claude-haiku-4-5","a":` + strings.Repeat("[", 300) + `1` + strings.Repeat("]", 300) + `}`)
	cases := map[string][]byte{
		"deep nesting":            deepBody,
		"plain duplicate model":   []byte(`{"model":"claude-haiku-4-5","model":"claude-opus-4-6","max_tokens":16,"messages":[{"role":"user","content":"hi"}]}`),
		"escaped duplicate model": []byte(`{"model":"claude-haiku-4-5","\u006dodel":"claude-opus-4-6","max_tokens":16,"messages":[{"role":"user","content":"hi"}]}`),
	}
	for name, body := range cases {
		t.Run(name, func(t *testing.T) {
			rec := postMessages(t.Context(), engine, body)
			require.Equal(t, http.StatusBadRequest, rec.Code)
			errObj := errorEnvelope(t, rec.Body.Bytes())
			assert.Equal(t, "invalid_request_error", errObj["type"])
			assert.False(t, provider.called, "upstream provider must not be called on rejected body")
		})
	}
}

func TestMessagesHandler_NoEligibleProviderReturns400(t *testing.T) {
	svc := newTestService(&fakeRouter{err: router.ErrNoEligibleProvider}, "", nil)
	engine := messagesEngine(svc)

	rec := postMessages(t.Context(), engine, []byte(validAnthropicBody))

	require.Equal(t, http.StatusBadRequest, rec.Code)
	errObj := errorEnvelope(t, rec.Body.Bytes())
	assert.Equal(t, "invalid_request_error", errObj["type"])
}

func TestMessagesHandler_InvalidRoutingKnobsReturns400(t *testing.T) {
	svc := newTestService(&fakeRouter{err: router.ErrInvalidRoutingKnobs}, "", nil)
	engine := messagesEngine(svc)

	rec := postMessages(t.Context(), engine, []byte(validAnthropicBody))

	require.Equal(t, http.StatusBadRequest, rec.Code)
	errObj := errorEnvelope(t, rec.Body.Bytes())
	assert.Equal(t, "invalid_request_error", errObj["type"])
}

func TestMessagesHandler_RoutingUnavailableReturns503WithRetryAfter(t *testing.T) {
	svc := newTestService(&fakeRouter{err: router.ErrRoutingUnavailable}, "", nil)
	engine := messagesEngine(svc)

	rec := postMessages(t.Context(), engine, []byte(validAnthropicBody))

	require.Equal(t, http.StatusServiceUnavailable, rec.Code)
	assert.Equal(t, "1", rec.Header().Get("Retry-After"))
	errObj := errorEnvelope(t, rec.Body.Bytes())
	assert.Equal(t, "api_error", errObj["type"])
}

func TestMessagesHandler_UnconfiguredStrategyReturns503(t *testing.T) {
	// No router wired for the requested strategy — it fails closed rather than falling back.
	svc := newTestService(&fakeRouter{decision: router.Decision{Provider: providers.ProviderAnthropic, Model: "claude-sonnet-4-5"}}, "", nil)
	engine := messagesEngine(svc)

	rec := httptest.NewRecorder()
	req := httptest.NewRequestWithContext(t.Context(), http.MethodPost, "/v1/messages", bytes.NewReader([]byte(validAnthropicBody)))
	req = req.WithContext(router.WithStrategy(req.Context(), router.Strategy("rl")))
	engine.ServeHTTP(rec, req)

	require.Equal(t, http.StatusServiceUnavailable, rec.Code)
	assert.Equal(t, "1", rec.Header().Get("Retry-After"))
	errObj := errorEnvelope(t, rec.Body.Bytes())
	assert.Equal(t, "api_error", errObj["type"])
	assert.Contains(t, errObj["message"], "selected policy router is not configured")
}

func TestMessagesHandler_ProviderNotConfiguredReturns502(t *testing.T) {
	svc := newTestService(&fakeRouter{decision: router.Decision{Provider: "not-a-real-provider", Model: "claude-sonnet-4-5"}}, "", nil)
	engine := messagesEngine(svc)

	rec := postMessages(t.Context(), engine, []byte(validAnthropicBody))

	require.Equal(t, http.StatusBadGateway, rec.Code)
	errObj := errorEnvelope(t, rec.Body.Bytes())
	assert.Equal(t, "api_error", errObj["type"])
	assert.Equal(t, "Provider not configured.", errObj["message"])
}

func TestMessagesHandler_UpstreamStatusErrorPassesThroughStatus(t *testing.T) {
	client := &fakeProviderClient{proxyErr: &providers.UpstreamStatusError{Status: http.StatusTooManyRequests}}
	svc := newTestService(
		&fakeRouter{decision: router.Decision{Provider: providers.ProviderAnthropic, Model: "claude-sonnet-4-5", Reason: "test"}},
		providers.ProviderAnthropic, client,
	)
	engine := messagesEngine(svc)

	rec := postMessages(t.Context(), engine, []byte(validAnthropicBody))

	require.Equal(t, http.StatusTooManyRequests, rec.Code)
	errObj := errorEnvelope(t, rec.Body.Bytes())
	assert.Equal(t, "api_error", errObj["type"])
}

func TestMessagesHandler_CrossFormatOverflowReturnsNativeError(t *testing.T) {
	const responsesOverflow = `event: response.created
data: {"type":"response.created","response":{"id":"resp_1","status":"in_progress","output":[]}}

event: error
data: {"type":"error","error":{"type":"invalid_request_error","code":"context_length_exceeded","message":"Your input exceeds the context window of this model."}}

event: response.failed
data: {"type":"response.failed","response":{"id":"resp_1","status":"failed","error":{"code":"context_length_exceeded","message":"Your input exceeds the context window of this model."},"output":[]}}

`
	for _, stream := range []bool{false, true} {
		t.Run(fmt.Sprintf("stream=%t", stream), func(t *testing.T) {
			client := &fakeProviderClient{proxyStatus: http.StatusOK, proxyBody: responsesOverflow, flushProxyBody: true, propagateProxyWriteErr: true}
			svc := proxy.WithStrategyPorts(proxy.NewService(
				&fakeRouter{decision: router.Decision{Provider: providers.ProviderOpenAI, Model: "gpt-5-mini", Reason: "test"}},
				dispatch.NewClients(map[string]providers.Client{providers.ProviderOpenAI: client}),
				nil, nil, false, providers.ProviderOpenAI, "gpt-5-mini", nil), hmm.ServingPorts())

			reqBody := fmt.Sprintf(`{"model":"gpt-5-mini","max_tokens":1024,"stream":%t,"messages":[{"role":"user","content":"hi"}]}`, stream)
			rec := postMessages(t.Context(), messagesEngine(svc), []byte(reqBody))

			require.Equal(t, http.StatusBadRequest, rec.Code)
			errObj := errorEnvelope(t, rec.Body.Bytes())
			assert.Equal(t, "invalid_request_error", errObj["type"])
			assert.Contains(t, errObj["message"], "prompt is too long")
			assert.NotContains(t, rec.Body.String(), "upstream Responses request failed")
		})
	}
}

func TestMessagesHandler_UnknownErrorReturns502(t *testing.T) {
	client := &fakeProviderClient{proxyErr: errors.New("boom: transport exploded")}
	svc := newTestService(
		&fakeRouter{decision: router.Decision{Provider: providers.ProviderAnthropic, Model: "claude-sonnet-4-5", Reason: "test"}},
		providers.ProviderAnthropic, client,
	)
	engine := messagesEngine(svc)

	rec := postMessages(t.Context(), engine, []byte(validAnthropicBody))

	require.Equal(t, http.StatusBadGateway, rec.Code)
	errObj := errorEnvelope(t, rec.Body.Bytes())
	assert.Equal(t, "api_error", errObj["type"])
}

func TestMessagesHandler_HappyPathServesUpstreamResponse(t *testing.T) {
	client := &fakeProviderClient{proxyStatus: http.StatusOK, proxyBody: `{"id":"msg_1","type":"message"}`}
	svc := newTestService(
		&fakeRouter{decision: router.Decision{Provider: providers.ProviderAnthropic, Model: "claude-sonnet-4-5", Reason: "test_reason"}},
		providers.ProviderAnthropic, client,
	)
	engine := messagesEngine(svc)

	rec := postMessages(t.Context(), engine, []byte(validAnthropicBody))

	require.Equal(t, http.StatusOK, rec.Code)
	assert.Equal(t, `{"id":"msg_1","type":"message"}`, rec.Body.String())
	assert.Equal(t, "claude-sonnet-4-5", rec.Header().Get("x-router-model"))
	assert.Equal(t, providers.ProviderAnthropic, rec.Header().Get("x-router-provider"))
	assert.Equal(t, "test_reason", rec.Header().Get("x-router-decision"))
}

func TestMessagesHandler_AgentShadowDoesNotUpsertRouterUser(t *testing.T) {
	users := &countingUserRepository{}
	authSvc := auth.NewService(nil, nil, nil, users, nil, nil, nil)
	provider := &fakeProviderClient{proxyBody: `{"id":"msg_eval","type":"message","role":"assistant","model":"claude-opus-4-8","content":[{"type":"text","text":"done"}],"stop_reason":"end_turn","usage":{"input_tokens":12,"output_tokens":3}}`}
	svc := newTestService(&fakeRouter{}, providers.ProviderAnthropic, provider)

	gin.SetMode(gin.TestMode)
	engine := gin.New()
	engine.Use(func(c *gin.Context) {
		c.Set("router_installation", &auth.Installation{ID: uuid.NewString()})
		ctx := context.WithValue(c.Request.Context(), requestcontext.AgentShadowEvalContextKey{}, requestcontext.AgentShadowEvaluation{
			Model: "claude-opus-4-8", RolloutID: "pilot-1", StateID: "state-1",
		})
		c.Request = c.Request.WithContext(ctx)
		c.Next()
	})
	engine.POST("/v1/messages", anthropicapi.MessagesHandler(svc, authSvc, errorVocabulary))
	body := []byte(`{"model":"claude-sonnet-4-5","messages":[{"role":"user","content":"hi"}],"metadata":{"user_id":"{\"account_uuid\":\"real-account\",\"email\":\"person@example.com\"}"},"max_tokens":4096}`)

	recorder := postMessages(t.Context(), engine, body)

	require.Equal(t, http.StatusOK, recorder.Code)
	assert.Zero(t, users.upserts, "eval traffic must not mutate router-user identity state")
}

// --- RouteHandler (/v1/route) ---

func routeEngine(svc *proxy.Service) *gin.Engine {
	gin.SetMode(gin.TestMode)
	engine := gin.New()
	engine.Use(func(c *gin.Context) {
		overrides := flags.Overrides{Strings: map[flags.Key]string{flags.KeyRouteDecisionFormat: string(flags.RouteDecisionFormatFull)}}
		c.Request = c.Request.WithContext(flags.WithOverrides(c.Request.Context(), overrides))
		c.Next()
	})
	engine.POST("/v1/route", anthropicapi.RouteHandler(svc, nil, compactRouteModelName))
	return engine
}

func TestRouteHandler_InvalidRoutingKnobsReturns400(t *testing.T) {
	svc := newTestService(&fakeRouter{err: router.ErrInvalidRoutingKnobs}, "", nil)
	engine := routeEngine(svc)

	rec := httptest.NewRecorder()
	engine.ServeHTTP(rec, httptest.NewRequestWithContext(t.Context(), http.MethodPost, "/v1/route", bytes.NewReader([]byte(validAnthropicBody))))

	require.Equal(t, http.StatusBadRequest, rec.Code)
	errObj := errorEnvelope(t, rec.Body.Bytes())
	assert.Equal(t, "invalid_request_error", errObj["type"])
}

func TestRouteHandler_PolicyPinUnavailableReturns503(t *testing.T) {
	svc := newTestService(&fakeRouter{err: fmt.Errorf("hmm: %w", router.ErrPolicyPinUnavailable)}, "", nil)
	engine := routeEngine(svc)

	rec := httptest.NewRecorder()
	engine.ServeHTTP(rec, httptest.NewRequestWithContext(t.Context(), http.MethodPost, "/v1/route", bytes.NewReader([]byte(validAnthropicBody))))

	require.Equal(t, http.StatusServiceUnavailable, rec.Code)
	errObj := errorEnvelope(t, rec.Body.Bytes())
	assert.Equal(t, "api_error", errObj["type"])
	assert.Equal(t, router.PolicyPinUnavailableReason, errObj["message"])
}

func TestRouteHandler_GenericRoutingErrorReturns502(t *testing.T) {
	svc := newTestService(&fakeRouter{err: errors.New("scorer exploded")}, "", nil)
	engine := routeEngine(svc)

	rec := httptest.NewRecorder()
	engine.ServeHTTP(rec, httptest.NewRequestWithContext(t.Context(), http.MethodPost, "/v1/route", bytes.NewReader([]byte(validAnthropicBody))))

	require.Equal(t, http.StatusBadGateway, rec.Code)
	errObj := errorEnvelope(t, rec.Body.Bytes())
	assert.Equal(t, "api_error", errObj["type"])
}

func TestRouteHandler_RequestTooLarge(t *testing.T) {
	svc := newTestService(&fakeRouter{}, "", nil)
	engine := routeEngine(svc)

	oversized := bytes.Repeat([]byte("a"), requestcontext.MaxRequestBodyBytes+1)
	rec := httptest.NewRecorder()
	engine.ServeHTTP(rec, httptest.NewRequestWithContext(t.Context(), http.MethodPost, "/v1/route", bytes.NewReader(oversized)))

	require.Equal(t, http.StatusRequestEntityTooLarge, rec.Code)
}

func TestRouteHandler_HappyPathReturnsDecision(t *testing.T) {
	decision := router.Decision{Provider: providers.ProviderAnthropic, Model: "claude-haiku-4-5", Reason: "cheap_and_cheerful"}
	svc := newTestService(&fakeRouter{decision: decision}, "", nil)
	engine := routeEngine(svc)

	rec := httptest.NewRecorder()
	engine.ServeHTTP(rec, httptest.NewRequestWithContext(t.Context(), http.MethodPost, "/v1/route", bytes.NewReader([]byte(validAnthropicBody))))

	require.Equal(t, http.StatusOK, rec.Code)
	var got map[string]any
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &got))
	assert.Equal(t, "claude-haiku-4-5", got["model"])
	assert.Equal(t, providers.ProviderAnthropic, got["provider"])
	assert.Equal(t, "cheap_and_cheerful", got["reason"])
	assert.Contains(t, got, "effort")
}

func TestRouteHandler_ReturnsTheEffortToSend(t *testing.T) {
	decision := router.Decision{Provider: providers.ProviderAnthropic, Model: "claude-opus-4-8", Effort: "high"}
	svc := newTestService(&fakeRouter{decision: decision}, "", nil)
	engine := routeEngine(svc)

	rec := httptest.NewRecorder()
	engine.ServeHTTP(rec, httptest.NewRequestWithContext(t.Context(), http.MethodPost, "/v1/route", bytes.NewReader([]byte(validAnthropicBody))))

	require.Equal(t, http.StatusOK, rec.Code)
	var got map[string]any
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &got))
	assert.Equal(t, "claude-opus-4-8", got["model"])
	assert.Equal(t, "high", got["effort"])
}

func TestRouteHandler_ForwardsAuthorizationForProviderEligibility(t *testing.T) {
	decision := router.Decision{Provider: providers.ProviderAnthropic, Model: "claude-haiku-4-5"}
	var got router.Request
	svc := proxy.WithDeps(newTestService(&fakeRouter{decision: decision, got: &got}, providers.ProviderAnthropic, &fakeProviderClient{}),
		proxy.Deps{BYOKOnly: true})
	engine := routeEngine(svc)
	req := httptest.NewRequestWithContext(t.Context(), http.MethodPost, "/v1/route", bytes.NewReader([]byte(validAnthropicBody)))
	req.Header.Set("Authorization", "Bearer sk-ant-oat01-claude-code-token")
	rec := httptest.NewRecorder()

	engine.ServeHTTP(rec, req)

	require.Equal(t, http.StatusOK, rec.Code)
	assert.Contains(t, got.EnabledProviders, providers.ProviderAnthropic)
}

func previewRouteEngine(svc *proxy.Service, authorized bool) *gin.Engine {
	gin.SetMode(gin.TestMode)
	engine := gin.New()
	engine.Use(func(c *gin.Context) {
		if authorized {
			c.Set("router_installation", &auth.Installation{ID: "eval-installation", PolicyHeaderOverridesEnabled: true})
		}
		c.Request = c.Request.WithContext(router.WithStrategy(c.Request.Context(), router.StrategyHMM))
		c.Next()
	})
	engine.POST("/v1/route/preview", anthropicapi.PreviewRouteHandler(svc))
	return engine
}

func TestPreviewRouteHandler_RejectsInstallationWithoutEvalAuthorization(t *testing.T) {
	engine := previewRouteEngine(newTestService(&fakeRouter{}, "", nil), false)
	recorder := httptest.NewRecorder()

	engine.ServeHTTP(recorder, httptest.NewRequestWithContext(t.Context(), http.MethodPost, "/v1/route/preview", bytes.NewReader([]byte(validAnthropicBody))))

	require.Equal(t, http.StatusForbidden, recorder.Code)
	errObj := errorEnvelope(t, recorder.Body.Bytes())
	assert.Equal(t, "permission_error", errObj["type"])
}

func TestPreviewRouteHandler_ReturnsFrozenPolicyPlan(t *testing.T) {
	previewer := &fakeRoutePreviewer{result: policy.PreviewResult{
		SchemaVersion:        policy.SchemaVersionV1,
		PolicyArtifactID:     "hmm-prod",
		PolicyArtifactSHA256: "sha256:artifact",
		RosterSHA256:         "sha256:roster",
		EligibleRosterIDs:    []string{"anthropic/claude-opus-4-8", "openai/gpt-5.5"},
	}}
	svc := proxy.WithDeps(newTestService(&fakeRouter{}, "", nil), proxy.Deps{Routing: &proxy.RoutingDeps{Strategies: []policy.StrategySpec{{
		Strategy: router.StrategyHMM,
		Router:   previewer,
	}}}})
	engine := previewRouteEngine(svc, true)
	recorder := httptest.NewRecorder()

	engine.ServeHTTP(recorder, httptest.NewRequestWithContext(t.Context(), http.MethodPost, "/v1/route/preview", bytes.NewReader([]byte(validAnthropicBody))))

	require.Equal(t, http.StatusOK, recorder.Code)
	assert.Contains(t, recorder.Body.String(), `"policy_artifact_sha256":"sha256:artifact"`)
	assert.Contains(t, recorder.Body.String(), `"eligible_roster_ids":["anthropic/claude-opus-4-8","openai/gpt-5.5"]`)
	require.NotNil(t, previewer.got)
	assert.False(t, previewer.got.TrainingAllowed)
}

// --- RouteAnthropicRequest InstallationID forwarding ---
//
// RouteAnthropicRequest is the dry-run /v1/route entry. It must forward
// InstallationID through the same uuid.Parse gate as ProxyMessages: any invalid
// string in the auth-stashed context value collapses to "" (so the HMM
// sidecar's `omitempty` drops the field), and a valid UUID round-trips.

func TestRouteAnthropicRequest_ForwardsValidInstallationIDUUIDVerbatim(t *testing.T) {
	installID := uuid.New()
	decision := router.Decision{Provider: providers.ProviderAnthropic, Model: "claude-haiku-4-5"}
	var got router.Request
	svc := newTestService(&fakeRouter{decision: decision, got: &got}, "", nil)

	ctx := context.WithValue(context.Background(), requestcontext.InstallationIDContextKey{}, installID.String())
	_, err := svc.RouteAnthropicRequest(ctx, []byte(validAnthropicBody), nil)
	require.NoError(t, err)
	assert.Equal(t, installID.String(), got.InstallationID,
		"valid installation UUID must round-trip to the HMM sidecar unchanged")
}

func TestRouteAnthropicRequest_DropsMalformedInstallationIDInsteadOfForwardingRaw(t *testing.T) {
	decision := router.Decision{Provider: providers.ProviderAnthropic, Model: "claude-haiku-4-5"}
	var got router.Request
	svc := newTestService(&fakeRouter{decision: decision, got: &got}, "", nil)

	// "not-a-uuid" is the regression case: pre-fix leaked through verbatim,
	// diverging tenant attribution from ProxyMessages (which drops invalid IDs).
	ctx := context.WithValue(context.Background(), requestcontext.InstallationIDContextKey{}, "not-a-uuid")
	_, err := svc.RouteAnthropicRequest(ctx, []byte(validAnthropicBody), nil)
	require.NoError(t, err)
	assert.Empty(t, got.InstallationID,
		"malformed installation ID must collapse to empty string so the HMM "+
			"sidecar omits the field, matching ProxyMessages's runTurnLoop behavior")
}

func TestRouteAnthropicRequest_DropsEmptyInstallationIDInsteadOfForwardingRaw(t *testing.T) {
	decision := router.Decision{Provider: providers.ProviderAnthropic, Model: "claude-haiku-4-5"}
	var got router.Request
	svc := newTestService(&fakeRouter{decision: decision, got: &got}, "", nil)

	ctx := context.WithValue(context.Background(), requestcontext.InstallationIDContextKey{}, "")
	_, err := svc.RouteAnthropicRequest(ctx, []byte(validAnthropicBody), nil)
	require.NoError(t, err)
	assert.Empty(t, got.InstallationID,
		"empty installation ID must collapse to empty string")
}

func TestRouteAnthropicRequest_DropsMissingInstallationIDInsteadOfForwardingRaw(t *testing.T) {
	decision := router.Decision{Provider: providers.ProviderAnthropic, Model: "claude-haiku-4-5"}
	var got router.Request
	svc := newTestService(&fakeRouter{decision: decision, got: &got}, "", nil)

	// No WithValue — request reached RouteAnthropicRequest with no
	// InstallationIDContextKey on the context at all.
	_, err := svc.RouteAnthropicRequest(context.Background(), []byte(validAnthropicBody), nil)
	require.NoError(t, err)
	assert.Empty(t, got.InstallationID,
		"missing installation ID context value must collapse to empty string")
}

// --- PassthroughHandler ---

func passthroughEngine(svc *proxy.Service) *gin.Engine {
	gin.SetMode(gin.TestMode)
	engine := gin.New()
	engine.POST("/v1/messages/count_tokens", anthropicapi.PassthroughHandler(svc, errorVocabulary))
	return engine
}

func TestPassthroughHandler_NotImplementedReturns501(t *testing.T) {
	client := &fakeProviderClient{passthroughErr: providers.ErrNotImplemented}
	svc := newTestService(&fakeRouter{}, providers.ProviderAnthropic, client)
	engine := passthroughEngine(svc)

	rec := httptest.NewRecorder()
	engine.ServeHTTP(rec, httptest.NewRequestWithContext(t.Context(), http.MethodPost, "/v1/messages/count_tokens", bytes.NewReader([]byte(validAnthropicBody))))

	require.Equal(t, http.StatusNotImplemented, rec.Code)
	errObj := errorEnvelope(t, rec.Body.Bytes())
	assert.Equal(t, "api_error", errObj["type"])
}

func TestPassthroughHandler_RequestTooLarge(t *testing.T) {
	svc := newTestService(&fakeRouter{}, "", nil)
	engine := passthroughEngine(svc)

	oversized := bytes.Repeat([]byte("a"), requestcontext.MaxRequestBodyBytes+1)
	rec := httptest.NewRecorder()
	engine.ServeHTTP(rec, httptest.NewRequestWithContext(t.Context(), http.MethodPost, "/v1/messages/count_tokens", bytes.NewReader(oversized)))

	require.Equal(t, http.StatusRequestEntityTooLarge, rec.Code)
}

func TestPassthroughHandler_HappyPath(t *testing.T) {
	client := &fakeProviderClient{proxyBody: `{"input_tokens":42}`}
	svc := newTestService(&fakeRouter{}, providers.ProviderAnthropic, client)
	engine := passthroughEngine(svc)

	rec := httptest.NewRecorder()
	engine.ServeHTTP(rec, httptest.NewRequestWithContext(t.Context(), http.MethodPost, "/v1/messages/count_tokens", bytes.NewReader([]byte(validAnthropicBody))))

	require.Equal(t, http.StatusOK, rec.Code)
	assert.Equal(t, `{"input_tokens":42}`, rec.Body.String())
}

func TestMessagesHandler_UnservableCompactionTellsClientNotToRetry(t *testing.T) {
	client := &fakeProviderClient{proxyErr: &providers.UpstreamErrorResponse{
		Status: http.StatusBadRequest,
		Body:   []byte(`{"message":"prompt is too long: 2100056 tokens \u003e 1000000 maximum"}`),
	}}
	svc := proxy.WithStrategyPorts(proxy.NewService(
		&fakeRouter{decision: router.Decision{Provider: providers.ProviderAnthropic, Model: "claude-sonnet-4-5", Reason: "test"}},
		dispatch.NewClients(map[string]providers.Client{providers.ProviderAnthropic: client}),
		nil, nil, false, providers.ProviderAnthropic, "claude-sonnet-4-5", nil), hmm.ServingPorts())

	body := `{"model":"claude-sonnet-4-5","max_tokens":4096,"messages":[{"role":"user","content":"Your task is to create a detailed summary of the conversation so far. Do not call any tools."}]}`

	rec := postMessages(t.Context(), messagesEngine(svc), []byte(body))

	require.Equal(t, http.StatusBadGateway, rec.Code)
	assert.Equal(t, "false", rec.Header().Get("x-should-retry"))
	assert.NotContains(t, rec.Body.String(), "Compact the conversation")
}

var errorVocabulary = ingress.ErrorVocabulary{Classify: proxy.ClassifyDispatchError, TerminalMessage: proxy.TerminalErrorMessage}

type capturingMessagesProxy struct {
	body []byte
	ctx  context.Context
}

func (p *capturingMessagesProxy) ProxyMessages(ctx context.Context, body []byte, w http.ResponseWriter, _ *http.Request) error {
	p.body, p.ctx = body, ctx
	w.WriteHeader(http.StatusOK)
	return nil
}

func TestMessagesHandler_UpstreamGatewayDropsClaudeCodeUserMetadata(t *testing.T) {
	gin.SetMode(gin.TestMode)
	body := []byte(`{"model":"weave-auto","max_tokens":4096,"messages":[{"role":"user","content":"hi"}],"metadata":{"user_id":"{\"device_id\":\"d1\",\"account_uuid\":\"a1\",\"session_id\":\"s1\",\"email\":\"engineer@example.com\"}"}}`)
	for name, gateway := range map[string]bool{"gateway": true, "direct": false} {
		t.Run(name, func(t *testing.T) {
			proxySvc := &capturingMessagesProxy{}
			engine := gin.New()
			engine.POST("/v1/messages", anthropicapi.MessagesHandler(proxySvc, nil, errorVocabulary))
			ctx := t.Context()
			if gateway {
				ctx = requestcontext.WithUpstreamGateway(ctx, requestcontext.UpstreamGatewaySession{Asserted: "signed-session"}, http.Header{})
			}
			req := httptest.NewRequestWithContext(ctx, http.MethodPost, "/v1/messages", bytes.NewReader(body))
			req.Header.Set("X-Weave-User-Email", "engineer@example.com")
			rec := httptest.NewRecorder()
			engine.ServeHTTP(rec, req)
			require.Equal(t, http.StatusOK, rec.Code)

			id := requestcontext.ClientIdentityFrom(proxySvc.ctx)
			if !gateway {
				assert.Equal(t, "engineer@example.com", id.Email, "direct callers keep their Claude Code identity")
				return
			}
			assert.NotContains(t, string(proxySvc.body), "engineer@example.com", "the inner call body must not carry the end user")
			assert.Empty(t, id.Email)
			assert.Empty(t, id.AccountID)
			assert.Equal(t, "signed-session", id.SessionID)
		})
	}
}

func TestMessagesHandler_OpenCodeNativeSessionHeaderIsTheSession(t *testing.T) {
	gin.SetMode(gin.TestMode)
	proxySvc := &capturingMessagesProxy{}
	engine := gin.New()
	engine.POST("/v1/messages", anthropicapi.MessagesHandler(proxySvc, nil, errorVocabulary))
	req := httptest.NewRequestWithContext(t.Context(), http.MethodPost, "/v1/messages", bytes.NewReader([]byte(validAnthropicBody)))
	req.Header.Set("User-Agent", "opencode/1.0.0")
	req.Header.Set(requestcontext.OpenCodeSessionHeader, "ses_opencode_route")
	rec := httptest.NewRecorder()

	engine.ServeHTTP(rec, req)

	require.Equal(t, http.StatusOK, rec.Code)
	assert.Equal(t, "ses_opencode_route", requestcontext.ClientIdentityFrom(proxySvc.ctx).SessionID)
}

func TestMessagesHandler_ToolWithoutInputSchemaReturns400(t *testing.T) {
	proxySvc := &capturingMessagesProxy{}
	engine := gin.New()
	engine.POST("/v1/messages", anthropicapi.MessagesHandler(proxySvc, nil, errorVocabulary))
	body := []byte(`{"model":"claude-sonnet-4-5","max_tokens":4096,"messages":[{"role":"user","content":"go"}],"tools":[{"name":"Read","description":"read a file"}]}`)

	rec := postMessages(t.Context(), engine, body)

	require.Equal(t, http.StatusBadRequest, rec.Code)
	errObj := errorEnvelope(t, rec.Body.Bytes())
	assert.Equal(t, "invalid_request_error", errObj["type"])
	assert.Contains(t, errObj["message"], "input_schema")
	assert.Contains(t, errObj["message"], "Read")
	assert.Nil(t, proxySvc.body, "an invalid tool declaration must not reach the proxy")
}

func TestMessagesHandler_ToolWithNullInputSchemaReturns400(t *testing.T) {
	proxySvc := &capturingMessagesProxy{}
	engine := gin.New()
	engine.POST("/v1/messages", anthropicapi.MessagesHandler(proxySvc, nil, errorVocabulary))
	body := []byte(`{"model":"claude-sonnet-4-5","max_tokens":4096,"messages":[{"role":"user","content":"go"}],"tools":[{"name":"Read","input_schema":null}]}`)

	rec := postMessages(t.Context(), engine, body)

	require.Equal(t, http.StatusBadRequest, rec.Code)
	assert.Equal(t, "invalid_request_error", errorEnvelope(t, rec.Body.Bytes())["type"])
}

func TestMessagesHandler_ToolWithInputSchemaPassesValidation(t *testing.T) {
	proxySvc := &capturingMessagesProxy{}
	engine := gin.New()
	engine.POST("/v1/messages", anthropicapi.MessagesHandler(proxySvc, nil, errorVocabulary))
	body := []byte(`{"model":"claude-sonnet-4-5","max_tokens":4096,"messages":[{"role":"user","content":"go"}],"tools":[{"name":"Read","input_schema":{"type":"object","properties":{"path":{"type":"string"}}}}]}`)

	rec := postMessages(t.Context(), engine, body)

	require.Equal(t, http.StatusOK, rec.Code)
	require.NotNil(t, proxySvc.body, "a valid tool declaration must reach the proxy")
}

func TestMessagesHandler_ServerToolWithoutInputSchemaPassesValidation(t *testing.T) {
	proxySvc := &capturingMessagesProxy{}
	engine := gin.New()
	engine.POST("/v1/messages", anthropicapi.MessagesHandler(proxySvc, nil, errorVocabulary))
	body := []byte(`{"model":"claude-sonnet-4-5","max_tokens":4096,"messages":[{"role":"user","content":"go"}],"tools":[{"type":"web_search_20250305","name":"web_search","max_uses":5},{"type":"custom","name":"Read","input_schema":{"type":"object","properties":{}}}]}`)

	rec := postMessages(t.Context(), engine, body)

	require.Equal(t, http.StatusOK, rec.Code)
	require.NotNil(t, proxySvc.body, "a built-in server tool needs no input_schema and must pass")
}

func TestRouteHandler_ToolWithoutInputSchemaReturns400LikeMessages(t *testing.T) {
	routed := &router.Request{}
	svc := newTestService(&fakeRouter{decision: router.Decision{Provider: providers.ProviderAnthropic, Model: "claude-haiku-4-5"}, got: routed}, "", nil)
	engine := routeEngine(svc)
	body := `{"model":"claude-sonnet-4-5","max_tokens":4096,"messages":[{"role":"user","content":"go"}],"tools":[{"name":"Read","description":"read a file"}]}`

	rec := httptest.NewRecorder()
	engine.ServeHTTP(rec, httptest.NewRequestWithContext(t.Context(), http.MethodPost, "/v1/route", bytes.NewReader([]byte(body))))

	require.Equal(t, http.StatusBadRequest, rec.Code, "/v1/route must reject the same tool declarations /v1/messages rejects")
	errObj := errorEnvelope(t, rec.Body.Bytes())
	assert.Equal(t, "invalid_request_error", errObj["type"])
	assert.Contains(t, errObj["message"], "input_schema")
	assert.Zero(t, *routed, "validation must reject before the router is consulted")
}
