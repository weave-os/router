package proxy_test

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"weave-os/router/internal/auth"
	"weave-os/router/internal/credentials"
	"weave-os/router/internal/dispatch"
	"weave-os/router/internal/providers"
	"weave-os/router/internal/proxy"
	"weave-os/router/internal/requestcontext"
	"weave-os/router/internal/router"
	"weave-os/router/internal/router/continuity"
	"weave-os/router/internal/router/hmm"
	"weave-os/router/internal/router/policy"
	"weave-os/router/internal/router/sessionpin"
	"weave-os/router/internal/routingpolicy"
	"weave-os/router/internal/telemetry/turnrecord"
	"weave-os/router/internal/translate"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

type fakePinStore struct {
	mu                     sync.Mutex
	pin                    sessionpin.Pin
	hasPin                 bool
	switchHistory          sessionpin.Pin
	hasHMMHistory          bool
	getErr                 error
	getCalls               int
	upserts                []sessionpin.Pin
	upsertCh               chan struct{}
	usages                 []sessionpin.Usage
	usageCh                chan struct{}
	incrementCalls         int
	incrementReturns       int // value returned by IncrementUpstreamErrors when hasPin is true
	resetCalls             int
	overloadIncrementCalls int
	overloadResetCalls     int
	disabledProviders      []string
	commandContinuations   map[string]sessionpin.Pin
	persistUpserts         bool
	demotions              []fakeDemotion
	routeDecisions         fakeRouteDecisions
}

// fakeDemotion is one recorded ExpireAndDemoteModel call.
type fakeDemotion struct {
	Role   string
	Model  string
	Reason sessionpin.DemotionReason
}

func newFakePinStore() *fakePinStore {
	return &fakePinStore{
		upsertCh:             make(chan struct{}, 16),
		usageCh:              make(chan struct{}, 16),
		commandContinuations: make(map[string]sessionpin.Pin),
	}
}

func (f *fakePinStore) Get(ctx context.Context, key [sessionpin.SessionKeyLen]byte, role string) (sessionpin.Pin, bool, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.getCalls++
	if f.getErr != nil {
		return sessionpin.Pin{}, false, f.getErr
	}
	if strings.HasSuffix(role, "_hmm_history") {
		if !f.hasHMMHistory {
			return sessionpin.Pin{}, false, nil
		}
		pin := f.switchHistory
		pin.SessionKey = key
		pin.Role = role
		return pin, true, nil
	}
	if strings.HasSuffix(role, "_cmd_next") {
		pin, found := f.commandContinuations[role]
		if !found {
			return sessionpin.Pin{}, false, nil
		}
		pin.SessionKey = key
		pin.Role = role
		return pin, true, nil
	}
	if !f.hasPin {
		return sessionpin.Pin{}, false, nil
	}
	pin := f.pin
	pin.SessionKey = key
	pin.Role = role
	return pin, true, nil
}

func (f *fakePinStore) Upsert(ctx context.Context, p sessionpin.Pin) error {
	f.mu.Lock()
	f.upserts = append(f.upserts, p)
	if strings.HasSuffix(p.Role, "_cmd_next") {
		f.commandContinuations[p.Role] = p
	} else if f.persistUpserts {
		f.pin = p
		f.hasPin = p.PinnedUntil.After(time.Now()) && p.Model != "" && p.Provider != ""
	}
	f.mu.Unlock()
	select {
	case f.upsertCh <- struct{}{}:
	default:
	}
	return nil
}

func (f *fakePinStore) Consume(ctx context.Context, key [sessionpin.SessionKeyLen]byte, role string, expected router.Strategy) (sessionpin.Pin, bool, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	pin, found := f.commandContinuations[role]
	if !found || !pin.PinnedUntil.After(time.Now()) {
		return sessionpin.Pin{}, false, nil
	}
	delete(f.commandContinuations, role)
	pin.SessionKey = key
	pin.Role = role
	return pin, true, nil
}

func (f *fakePinStore) UpdateUsage(ctx context.Context, key [sessionpin.SessionKeyLen]byte, role string, usage sessionpin.Usage) error {
	f.mu.Lock()
	f.usages = append(f.usages, usage)
	f.mu.Unlock()
	select {
	case f.usageCh <- struct{}{}:
	default:
	}
	return nil
}

func (f *fakePinStore) IncrementUpstreamErrors(ctx context.Context, key [sessionpin.SessionKeyLen]byte, role string, expected router.Strategy) (int, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.incrementCalls++
	if !f.hasPin {
		return 0, nil
	}
	return f.incrementReturns, nil
}

func (f *fakePinStore) ResetUpstreamErrors(ctx context.Context, key [sessionpin.SessionKeyLen]byte, role string, expected router.Strategy) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.resetCalls++
	return nil
}

func (f *fakePinStore) IncrementOverloadErrors(ctx context.Context, key [sessionpin.SessionKeyLen]byte, role string, expected router.Strategy) (int, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.overloadIncrementCalls++
	if !f.hasPin {
		return 0, nil
	}
	// Real (accumulating) counter so multi-turn integration tests observe
	// consecutive strikes, unlike IncrementUpstreamErrors' canned return.
	f.pin.ConsecutiveOverloadErrors++
	return f.pin.ConsecutiveOverloadErrors, nil
}

func (f *fakePinStore) ResetOverloadErrors(ctx context.Context, key [sessionpin.SessionKeyLen]byte, role string, expected router.Strategy) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.overloadResetCalls++
	if f.hasPin {
		f.pin.ConsecutiveOverloadErrors = 0
	}
	return nil
}

func (f *fakePinStore) ExpireAndDemoteModel(_ context.Context, expired sessionpin.Pin, model string, reason sessionpin.DemotionReason) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.demotions = append(f.demotions, fakeDemotion{Role: expired.Role, Model: model, Reason: reason})
	return nil
}

func (f *fakePinStore) DisableProvider(ctx context.Context, key [sessionpin.SessionKeyLen]byte, role, provider string, expected router.Strategy) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.disabledProviders = append(f.disabledProviders, provider)
	if f.hasPin {
		for _, p := range f.pin.DisabledProviders {
			if p == provider {
				return nil
			}
		}
		f.pin.DisabledProviders = append(f.pin.DisabledProviders, provider)
		f.pin.ConsecutiveOverloadErrors = 0
	}
	return nil
}

func (f *fakePinStore) SweepExpired(ctx context.Context) error { return nil }

func waitForUpsert(t *testing.T, store *fakePinStore) {
	t.Helper()
	select {
	case <-store.upsertCh:
	case <-time.After(2 * time.Second):
		t.Fatal("expected an async pin upsert within 2s; none observed")
	}
}

func assertOnlyHMMHistoryUpserts(t *testing.T, store *fakePinStore) {
	t.Helper()
	require.NotEmpty(t, store.upserts, "HMM turns should persist switch history")
	for _, p := range store.upserts {
		assert.True(t, strings.HasSuffix(p.Role, "_hmm_history"), "HMM must not write the active routing pin role")
		assert.True(t, p.Reason == "hmm_history" || strings.HasPrefix(strings.TrimSpace(p.Reason), "hmm_policy"), "HMM history must retain an HMM marker")
		assert.NotEmpty(t, p.Provider, "HMM history rows retain provider for cache TTL math")
		assert.Empty(t, p.Model, "HMM history rows must not be routable")
	}
}

func newPinSvc(fr *fakeRouter, store *fakePinStore) *proxy.Service {
	return proxy.WithStrategyPorts(proxy.NewService(
		fr,
		dispatch.NewClients(map[string]providers.Client{providers.ProviderAnthropic: &fakeProvider{}}),
		nil,
		store,
		false,
		providers.ProviderAnthropic,
		"claude-haiku-4-5",
		nil), hmm.ServingPorts())

}

func newPinSvcWithTelemetry(fr *fakeRouter, store *fakePinStore, telemetry turnrecord.TelemetryRepository) *proxy.Service {
	return proxy.WithStrategyPorts(proxy.NewService(
		fr,
		dispatch.NewClients(map[string]providers.Client{providers.ProviderAnthropic: &fakeProvider{}}),
		nil,
		store,
		false,
		providers.ProviderAnthropic,
		"claude-haiku-4-5",
		telemetry), hmm.ServingPorts())

}

func authedCtx(installationID string) context.Context {
	ctx := context.WithValue(context.Background(), requestcontext.APIKeyIDContextKey{}, "key-1")
	return context.WithValue(ctx, requestcontext.InstallationIDContextKey{}, installationID)
}

// authedCtxWithExternalKey also stashes a BYOK ExternalAPIKey, as the auth
// middleware does at runtime.
func authedCtxWithExternalKey(installationID, provider string, plaintext []byte) context.Context {
	ctx := authedCtx(installationID)
	keys := []*auth.ExternalAPIKey{{
		InstallationID: installationID,
		Provider:       provider,
		Plaintext:      plaintext,
	}}
	return context.WithValue(ctx, credentials.ExternalAPIKeysContextKey{}, keys)
}

const pinTestBody = `{
	"model":"claude-opus-4-7",
	"system":"sys",
	"messages":[{"role":"user","content":"original prompt"}]
}`

const nativeWebSearchSubTurnBody = `{
	"model":"claude-opus-4-8",
	"tools":[{"type":"web_search_20250305","name":"web_search"}],
	"tool_choice":{"type":"tool","name":"web_search"},
	"messages":[{"role":"user","content":"Perform a web search for the query: git-ai latest release"}]
}`

func TestService_NativeWebSearchSubTurnPassesThroughRequestedModel(t *testing.T) {
	for _, requestedModel := range []string{"claude-opus-4-8", "claude-opus-5"} {
		t.Run(requestedModel, func(t *testing.T) {
			store := newFakePinStore()
			fr := &fakeRouter{decision: router.Decision{
				Provider: providers.ProviderAnthropic,
				Model:    "claude-fable-5-2",
				Reason:   "hmm_policy",
			}}
			svc := newPinSvc(fr, store)
			body := strings.Replace(nativeWebSearchSubTurnBody, "claude-opus-4-8", requestedModel, 1)

			rec := httptest.NewRecorder()
			httpReq := httptest.NewRequestWithContext(t.Context(), http.MethodPost, "/v1/messages", strings.NewReader(""))
			require.NoError(t, svc.ProxyMessages(
				authedCtx(uuid.New().String()),
				[]byte(body),
				rec,
				httpReq,
			))

			assert.Zero(t, fr.routeCalls, "an isolated search sub-turn must bypass policy scoring")
			assert.Equal(t, requestedModel, rec.Header().Get(requestcontext.HeaderRouterModel))
			assert.Equal(t, providers.ProviderAnthropic, rec.Header().Get(requestcontext.HeaderRouterProvider))
			assert.Equal(t, "native_web_search_passthrough", rec.Header().Get(requestcontext.HeaderRouterDecision))
			assert.Empty(t, store.upserts, "an isolated search sub-turn must not create a session pin")
			assert.Zero(t, store.resetCalls, "pass-through must not mutate a parent pin's error state")
			assert.Zero(t, store.overloadResetCalls, "pass-through must not mutate a parent pin's overload state")
		})
	}
}

func TestService_InContextNativeWebSearchKeepsAnthropicPin(t *testing.T) {
	store := newFakePinStore()
	store.hasPin = true
	store.pin = sessionpin.Pin{
		Provider:      providers.ProviderAnthropic,
		Model:         "claude-opus-5",
		Reason:        "cluster:v0.2",
		PinnedUntil:   time.Now().Add(30 * time.Minute),
		FirstPinnedAt: time.Now().Add(-5 * time.Minute),
	}
	fr := &fakeRouter{decision: router.Decision{
		Provider: providers.ProviderAnthropic,
		Model:    "claude-fable-5-2",
		Reason:   "cluster:v0.2",
	}}
	svc := newPinSvc(fr, store).WithIngress(scopedSearchFormats())
	body := []byte(`{
		"model":"claude-opus-4-8",
		"tools":[{"type":"web_search_20250305","name":"web_search"}],
		"tool_choice":{"type":"tool","name":"web_search"},
		"messages":[
			{"role":"user","content":"research the release"},
			{"role":"assistant","content":"I'll search for it."},
			{"role":"user","content":"Perform a web search for the query: git-ai latest release"}
		]
	}`)

	rec := httptest.NewRecorder()
	httpReq := httptest.NewRequestWithContext(t.Context(), http.MethodPost, "/v1/messages", strings.NewReader(""))
	require.NoError(t, svc.ProxyMessages(authedCtx(uuid.New().String()), body, rec, httpReq))

	assert.Equal(t, 1, fr.routeCalls, "an in-context search turn must retain normal pin-aware routing")
	require.NotNil(t, fr.capturedReq)
	assert.False(t, fr.capturedReq.TranslationRequirements.CitationsOrSearch,
		"advertising native search without using it must not constrain policy routing")
	assert.Equal(t, "claude-opus-5", rec.Header().Get(requestcontext.HeaderRouterModel))
	waitForUpsert(t, store)
}

func TestService_NativeSearchResultHistoryFiltersPolicyCandidatesInGo(t *testing.T) {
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
		WithIngress(scopedSearchFormats())
	body := []byte(`{
		"model":"claude-opus-4-8",
		"tools":[{"type":"web_search_20250305","name":"web_search"}],
		"messages":[
			{"role":"user","content":"find the release"},
			{"role":"assistant","content":[{"type":"server_tool_use","id":"srvtoolu_1","name":"web_search","input":{"query":"release"}}]},
			{"role":"user","content":[{"type":"web_search_tool_result","tool_use_id":"srvtoolu_1","content":[]}]}
		]
	}`)

	rec := httptest.NewRecorder()
	httpReq := httptest.NewRequestWithContext(t.Context(), http.MethodPost, "/v1/messages", strings.NewReader(""))
	require.NoError(t, svc.ProxyMessages(authedCtx(uuid.New().String()), body, rec, httpReq))

	assert.Equal(t, 1, fr.routeCalls)
	require.NotNil(t, fr.capturedReq)
	assert.True(t, fr.capturedReq.TranslationRequirements.CitationsOrSearch)
	assert.Equal(t, map[string]struct{}{providers.ProviderAnthropic: {}}, fr.capturedReq.EnabledProviders,
		"Go must constrain search-history routing before the policy scorer runs")
}

// Pin vs. divergent scorer recommendation: planner stays on the pin under
// ReasonNoPriorUsage since there's no cache-warm evidence yet to justify eviction.
func TestService_SessionPin_PostgresHitKeepsPinnedModel(t *testing.T) {
	store := newFakePinStore()
	store.hasPin = true
	store.pin = sessionpin.Pin{
		Provider:      "anthropic",
		Model:         "claude-haiku-4-5",
		Reason:        "cluster:v0.2",
		PinnedUntil:   time.Now().Add(30 * time.Minute),
		FirstPinnedAt: time.Now().Add(-5 * time.Minute),
	}
	fr := &fakeRouter{decision: router.Decision{Provider: "anthropic", Model: "claude-opus-4-7", Reason: "cluster:v0.2"}}
	svc := newPinSvc(fr, store)

	ctx := authedCtx(uuid.New().String())
	rec := httptest.NewRecorder()
	httpReq := httptest.NewRequestWithContext(t.Context(), http.MethodPost, "/v1/messages", strings.NewReader(""))
	require.NoError(t, svc.ProxyMessages(ctx, []byte(pinTestBody), rec, httpReq))

	// Scorer runs even on a pin hit, but planner keeps the pin (no prior-turn usage).
	assert.Equal(t, 1, fr.routeCalls, "scorer runs every MainLoop turn under the planner")
	assert.Equal(t, "claude-haiku-4-5", rec.Header().Get(requestcontext.HeaderRouterModel))
	waitForUpsert(t, store)
}

// A text-only pin must not serve an image turn (DeepInfra 405s on GLM-5.1
// image input). Drop the pin and route fresh, but don't add it to
// ExcludedModels: that's a hard filter that could empty the pool on an
// OSS-only self-host, unlike the scorer's soft image-input filter.
func TestService_SessionPin_ImageTurnEvictsTextOnlyPin(t *testing.T) {
	store := newFakePinStore()
	store.hasPin = true
	store.pin = sessionpin.Pin{
		Provider:      "deepinfra",
		Model:         "z-ai/glm-5.1",
		Reason:        "cluster:v0.57",
		PinnedUntil:   time.Now().Add(30 * time.Minute),
		FirstPinnedAt: time.Now().Add(-5 * time.Minute),
	}
	fr := &fakeRouter{decision: router.Decision{Provider: "anthropic", Model: "claude-opus-4-7", Reason: "cluster:v0.57"}}
	svc := newPinSvc(fr, store)

	imageBody := []byte(`{
		"model":"claude-opus-4-7",
		"system":"sys",
		"messages":[{"role":"user","content":[
			{"type":"text","text":"what is in this screenshot"},
			{"type":"image","source":{"type":"base64","media_type":"image/png","data":"AAA"}}
		]}]
	}`)

	ctx := authedCtx(uuid.New().String())
	rec := httptest.NewRecorder()
	httpReq := httptest.NewRequestWithContext(t.Context(), http.MethodPost, "/v1/messages", strings.NewReader(""))
	require.NoError(t, svc.ProxyMessages(ctx, imageBody, rec, httpReq))

	require.NotNil(t, fr.capturedReq, "scorer must run after the text-only pin is dropped")
	assert.True(t, fr.capturedReq.HasImages, "routing request must carry the image signal")
	_, excluded := fr.capturedReq.Candidates.ExcludedModels["z-ai/glm-5.1"]
	assert.False(t, excluded, "pin must be dropped, not hard-excluded; the scorer's image filter drops it softly")
	assert.Equal(t, "claude-opus-4-7", rec.Header().Get(requestcontext.HeaderRouterModel),
		"served model must be the image-capable fresh decision, not the text-only pin")
}

// Every turn must consult Postgres for its pin — there is no in-process cache.
func TestService_SessionPin_EveryTurnReadsPostgres(t *testing.T) {
	store := newFakePinStore()
	fr := &fakeRouter{decision: router.Decision{Provider: "anthropic", Model: "claude-haiku-4-5", Reason: "fresh"}}
	svc := newPinSvc(fr, store)

	ctx := authedCtx(uuid.New().String())

	rec1 := httptest.NewRecorder()
	httpReq1 := httptest.NewRequestWithContext(t.Context(), http.MethodPost, "/v1/messages", strings.NewReader(""))
	require.NoError(t, svc.ProxyMessages(ctx, []byte(pinTestBody), rec1, httpReq1))
	require.Equal(t, 1, fr.routeCalls)
	require.Equal(t, 3, store.getCalls, "first turn reads force control, active pin, and HMM history")

	rec2 := httptest.NewRecorder()
	httpReq2 := httptest.NewRequestWithContext(t.Context(), http.MethodPost, "/v1/messages", strings.NewReader(""))
	require.NoError(t, svc.ProxyMessages(ctx, []byte(pinTestBody), rec2, httpReq2))
	assert.Equal(t, 2, fr.routeCalls, "planner re-evaluates every MainLoop turn")
	assert.Equal(t, 6, store.getCalls, "second turn must also read Postgres — there is no in-process cache")
}

func TestService_SessionPin_StoreErrorFallsThroughToFreshRoute(t *testing.T) {
	store := newFakePinStore()
	store.getErr = errors.New("postgres unreachable")
	fr := &fakeRouter{decision: router.Decision{Provider: "anthropic", Model: "claude-haiku-4-5", Reason: "fresh"}}
	svc := newPinSvc(fr, store)

	ctx := authedCtx(uuid.New().String())
	rec := httptest.NewRecorder()
	httpReq := httptest.NewRequestWithContext(t.Context(), http.MethodPost, "/v1/messages", strings.NewReader(""))
	require.NoError(t, svc.ProxyMessages(ctx, []byte(pinTestBody), rec, httpReq))

	assert.Equal(t, 1, fr.routeCalls, "pin-store error must fall through to the cluster scorer (fail-open per D5)")
}

func TestService_SessionPin_ExpiredPinIsIgnored(t *testing.T) {
	store := newFakePinStore()
	store.hasPin = true
	store.pin = sessionpin.Pin{
		Provider:    "anthropic",
		Model:       "claude-haiku-4-5",
		PinnedUntil: time.Now().Add(-1 * time.Minute), // expired
	}
	fr := &fakeRouter{decision: router.Decision{Provider: "anthropic", Model: "claude-opus-4-7", Reason: "fresh"}}
	svc := newPinSvc(fr, store)

	ctx := authedCtx(uuid.New().String())
	rec := httptest.NewRecorder()
	httpReq := httptest.NewRequestWithContext(t.Context(), http.MethodPost, "/v1/messages", strings.NewReader(""))
	require.NoError(t, svc.ProxyMessages(ctx, []byte(pinTestBody), rec, httpReq))

	assert.Equal(t, 1, fr.routeCalls, "expired pin must not be served (sweep races leave stale rows)")
	assert.Equal(t, "claude-opus-4-7", rec.Header().Get(requestcontext.HeaderRouterModel))
}

// compactionBody triggers the compaction detector (§3.4).
const compactionBody = `{
	"model":"claude-opus-4-7",
	"system":"Your task is to create a detailed summary of the conversation so far.",
	"messages":[{"role":"user","content":"go"}]
}`

// exploreBody marks an Explore sub-agent dispatch (§3.4).
const exploreBody = `{
	"model":"claude-opus-4-7",
	"metadata":{"user_id":"subagent:Explore"},
	"messages":[{"role":"user","content":"list go files"}]
}`

// classifierBody: small max_tokens, no tools — DetectFromEnvelope tags this
// Classifier. It is scored like a main-loop turn but never reads or writes a
// session pin.
const classifierBody = `{"model":"claude-haiku-4-5","max_tokens":5,"messages":[{"role":"user","content":"hello"}]}`

// A classifier is a fresh context window (its own system prompt, no shared
// prefix with the main loop), so it is served on the model the client asked
// for rather than the deployment hard pin — prod 2026-09: Gemini 3.x
// hard-pinned here failed 99.5% of Claude Code's security-monitor verdicts.
func TestService_Classifier_ServesRequestedModelNotHardPinned(t *testing.T) {
	store := newFakePinStore()
	fr := &fakeRouter{decision: router.Decision{Provider: "anthropic", Model: "claude-opus-4-7", Reason: "cluster"}}
	svc := newPinSvc(fr, store)

	ctx := authedCtx(uuid.New().String())
	rec := httptest.NewRecorder()
	httpReq := httptest.NewRequestWithContext(t.Context(), http.MethodPost, "/v1/messages", strings.NewReader(""))
	require.NoError(t, svc.ProxyMessages(ctx, []byte(classifierBody), rec, httpReq))

	assert.Equal(t, 0, fr.routeCalls, "an API-billed classifier is served on the requested model")
	assert.Equal(t, "claude-haiku-4-5", rec.Header().Get(requestcontext.HeaderRouterModel))
	assert.Equal(t, "classifier_requested_model", rec.Header().Get(requestcontext.HeaderRouterDecision))
	assert.Equal(t, 1, store.getCalls, "classifier checks force-model state only, never the conversation pin")

	select {
	case <-store.upsertCh:
		t.Fatal("classifier turn must not write a session pin (would leak into the conversation that follows)")
	case <-time.After(100 * time.Millisecond):
	}
	select {
	case <-store.usageCh:
		t.Fatal("classifier turn must not record pin usage")
	case <-time.After(100 * time.Millisecond):
	}
}

// An anchored conversation pin must not be applied to a classifier: the
// security-monitor prompt is not the conversation the pin was scored for.
func TestService_Classifier_IgnoresExistingSessionPin(t *testing.T) {
	store := newFakePinStore()
	store.pin = sessionpin.Pin{Provider: "anthropic", Model: "claude-sonnet-4-6", Reason: "cluster", PinnedUntil: time.Now().Add(30 * time.Minute)}
	store.hasPin = true
	fr := &fakeRouter{decision: router.Decision{Provider: "anthropic", Model: "claude-opus-4-7", Reason: "cluster"}}
	svc := newPinSvc(fr, store)

	ctx := authedCtx(uuid.New().String())
	rec := httptest.NewRecorder()
	httpReq := httptest.NewRequestWithContext(t.Context(), http.MethodPost, "/v1/messages", strings.NewReader(""))
	require.NoError(t, svc.ProxyMessages(ctx, []byte(classifierBody), rec, httpReq))

	assert.Equal(t, "claude-haiku-4-5", rec.Header().Get(requestcontext.HeaderRouterModel), "the session pin must not replace the requested model")
}

// Regression guard: excluded_models must be honored on the hard-pin tier too.
// Prod symptom: an excluded gemini model still got all utility traffic
// because the hard-pin path never consulted req.ExcludedModels.
func TestService_HardPin_TitleGen_AppliesExcludedModels(t *testing.T) {
	store := newFakePinStore()
	fr := &fakeRouter{decision: router.Decision{Provider: "anthropic", Model: "claude-opus-4-7", Reason: "cluster"}}

	const excludedModel = "gemini-3.1-flash-lite-preview"
	const allowedFallback = "claude-haiku-4-5"

	// The preferred candidate is excluded, so the resolver must fall through
	// to the next allowed candidate.
	resolver := func(req proxy.HardPinRequest) (string, string, bool) {
		if _, denied := req.ExcludedModels[excludedModel]; !denied {
			return providers.ProviderGoogle, excludedModel, true
		}
		return providers.ProviderAnthropic, allowedFallback, true
	}

	// Both upstreams answer 200 so the served model reflects the hard-pin, not a failover.
	okResp := func(w http.ResponseWriter) {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusOK)
		_, _ = io.WriteString(w, `{"id":"msg_1","type":"message","role":"assistant","content":[{"type":"text","text":"ok"}],"stop_reason":"end_turn"}`)
	}
	providerMap := map[string]providers.Client{
		providers.ProviderAnthropic: &fakeProvider{proxyResponse: okResp},
		providers.ProviderGoogle:    &fakeProvider{proxyResponse: okResp},
	}
	svc := proxy.WithStrategyPorts(proxy.NewService(
		fr, dispatch.NewClients(providerMap), nil, store, false,
		providers.ProviderGoogle, excludedModel,
		nil), hmm.ServingPorts()).
		WithExplicitUtilityHardPin(true).WithHardPinResolver(resolver)

	ctx := context.WithValue(authedCtx(uuid.New().String()),
		requestcontext.InstallationExcludedModelsContextKey{}, []string{excludedModel})
	rec := httptest.NewRecorder()
	httpReq := httptest.NewRequestWithContext(t.Context(), http.MethodPost, "/v1/messages", strings.NewReader(""))
	require.NoError(t, svc.ProxyMessages(ctx, []byte(titleGenBody), rec, httpReq))

	assert.Equal(t, 0, fr.routeCalls, "title generation must bypass the cluster scorer")
	assert.Equal(t, allowedFallback, rec.Header().Get(requestcontext.HeaderRouterModel),
		"hard-pin must skip the excluded model and serve an allowed candidate")
	assert.NotEqual(t, excludedModel, rec.Header().Get(requestcontext.HeaderRouterModel),
		"excluded model must never be served on the hard-pin tier")
}

func TestService_CompactionWithoutSessionPinIsScored(t *testing.T) {
	store := newFakePinStore()
	fr := &fakeRouter{decision: router.Decision{Provider: "anthropic", Model: "claude-opus-4-7", Reason: "cluster"}}
	svc := newPinSvc(fr, store)

	ctx := authedCtx(uuid.New().String())
	rec := httptest.NewRecorder()
	httpReq := httptest.NewRequestWithContext(t.Context(), http.MethodPost, "/v1/messages", strings.NewReader(""))
	require.NoError(t, svc.ProxyMessages(ctx, []byte(compactionBody), rec, httpReq))

	assert.Equal(t, 1, fr.routeCalls, "compaction without a session pin is scored, not hard-pinned")
	assert.Equal(t, "claude-opus-4-7", rec.Header().Get(requestcontext.HeaderRouterModel))

	select {
	case <-store.upsertCh:
	case <-time.After(time.Second):
		t.Fatal("a scored compaction anchors the session pin")
	}
}

func TestService_HardPin_ExploreRoutesToHaikuWhenFlagOn(t *testing.T) {
	store := newFakePinStore()
	fr := &fakeRouter{decision: router.Decision{Provider: "anthropic", Model: "claude-opus-4-7", Reason: "cluster"}}
	svc := proxy.WithStrategyPorts(proxy.NewService(
		fr,
		dispatch.NewClients(map[string]providers.Client{providers.ProviderAnthropic: &fakeProvider{}}),
		nil,
		store,
		true,
		providers.ProviderAnthropic,
		"claude-haiku-4-5",
		nil), hmm.ServingPorts())

	// The legacy hardPinExplore default only applies to non-HMM strategies.
	ctx := router.WithStrategy(authedCtx(uuid.New().String()), router.Strategy("rl"))
	rec := httptest.NewRecorder()
	httpReq := httptest.NewRequestWithContext(t.Context(), http.MethodPost, "/v1/messages", strings.NewReader(""))
	require.NoError(t, svc.ProxyMessages(ctx, []byte(exploreBody), rec, httpReq))

	assert.Equal(t, 0, fr.routeCalls, "Explore must bypass cluster scorer when hardPinExplore=on")
	assert.Equal(t, "claude-haiku-4-5", rec.Header().Get(requestcontext.HeaderRouterModel))

	select {
	case <-store.upsertCh:
		t.Fatal("Explore hard-pin turn must not write a session pin")
	case <-time.After(100 * time.Millisecond):
	}
}

func TestService_HardPin_HMMExploreBypassesBootHardPin(t *testing.T) {
	store := newFakePinStore()
	fr := &fakeRouter{decision: router.Decision{
		Provider: providers.ProviderAnthropic,
		Model:    "claude-opus-4-7",
		Reason:   "hmm_policy:tool_execution(label=explore)",
		Metadata: &router.RoutingMetadata{Strategy: string(router.StrategyHMM)},
	}}
	svc := proxy.WithStrategyPorts(proxy.NewService(
		fr,
		dispatch.NewClients(map[string]providers.Client{providers.ProviderAnthropic: &fakeProvider{}}),
		nil,
		store,
		true,
		providers.ProviderAnthropic,
		"claude-haiku-4-5",
		nil), hmm.ServingPorts()).
		WithHMMRouter(fr)

	ctx := router.WithStrategy(authedCtx(uuid.New().String()), router.StrategyHMM)
	rec := httptest.NewRecorder()
	httpReq := httptest.NewRequestWithContext(t.Context(), http.MethodPost, "/v1/messages", strings.NewReader(""))
	require.NoError(t, svc.ProxyMessages(ctx, []byte(exploreBody), rec, httpReq))

	assert.Equal(t, 1, fr.routeCalls, "HMM strategy must classify subagent dispatch instead of boot-hard-pinning Explore")
	assert.Equal(t, "claude-opus-4-7", rec.Header().Get(requestcontext.HeaderRouterModel))
}

func TestService_HMMSubAgentUsesFreshDecision(t *testing.T) {
	store := newFakePinStore()
	store.hasPin = true
	store.pin = sessionpin.Pin{
		Provider:    providers.ProviderAnthropic,
		Model:       "claude-haiku-4-5",
		Reason:      "hmm_policy:tool_execution(label=explore)",
		PinnedUntil: time.Now().Add(time.Hour),
	}
	fr := &fakeRouter{decision: router.Decision{
		Provider: providers.ProviderAnthropic,
		Model:    "claude-opus-4-7",
		Reason:   "hmm_policy(label=maximum)",
		Metadata: &router.RoutingMetadata{Strategy: string(router.StrategyHMM)},
	}}
	svc := newPinSvc(fr, store).WithHMMRouter(fr)

	ctx := router.WithStrategy(authedCtx(uuid.New().String()), router.StrategyHMM)
	rec := httptest.NewRecorder()
	httpReq := httptest.NewRequestWithContext(t.Context(), http.MethodPost, "/v1/messages", strings.NewReader(""))
	require.NoError(t, svc.ProxyMessages(ctx, []byte(exploreBody), rec, httpReq))

	assert.Equal(t, 1, fr.routeCalls, "subagent HMM turns may still score for diagnostics")
	assert.Equal(t, "claude-opus-4-7", rec.Header().Get(requestcontext.HeaderRouterModel),
		"an HMM Explore subagent must follow the fresh sidecar decision instead of an existing execution pin")
	store.mu.Lock()
	assertOnlyHMMHistoryUpserts(t, store)
	store.mu.Unlock()
}

func TestService_HardPin_ExploreFallsThroughWhenFlagOff(t *testing.T) {
	store := newFakePinStore()
	fr := &fakeRouter{decision: router.Decision{Provider: "anthropic", Model: "claude-opus-4-7", Reason: "cluster"}}
	svc := newPinSvc(fr, store) // hardPinExplore=false

	ctx := authedCtx(uuid.New().String())
	rec := httptest.NewRecorder()
	httpReq := httptest.NewRequestWithContext(t.Context(), http.MethodPost, "/v1/messages", strings.NewReader(""))
	require.NoError(t, svc.ProxyMessages(ctx, []byte(exploreBody), rec, httpReq))

	assert.Equal(t, 1, fr.routeCalls, "Explore must fall through when hardPinExplore=off")
	assert.Equal(t, "claude-opus-4-7", rec.Header().Get(requestcontext.HeaderRouterModel))
}

// WithSubAgentOverride must route SubAgentDispatch turns to the configured
// pair instead of the shared hardPinProvider/hardPinModel — even with
// hardPinExplore off, since an explicit override implies the operator wants
// sub-agents pinned regardless of that legacy flag.
func TestService_HardPin_SubAgentOverrideRoutesIndependentlyOfHardPin(t *testing.T) {
	store := newFakePinStore()
	fr := &fakeRouter{decision: router.Decision{Provider: "anthropic", Model: "claude-opus-4-7", Reason: "cluster"}}
	// OpenRouter speaks the OpenAI-compat wire format, so the fake response
	// must be a valid chat-completion body for the cross-format translation
	// back to the Anthropic-shaped client response to succeed.
	openRouterResp := func(w http.ResponseWriter) {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusOK)
		_, _ = io.WriteString(w, `{"id":"chatcmpl_1","object":"chat.completion","choices":[{"index":0,"message":{"role":"assistant","content":"ok"},"finish_reason":"stop"}]}`)
	}
	svc := proxy.WithStrategyPorts(proxy.NewService(
		fr,
		dispatch.NewClients(map[string]providers.Client{
			providers.ProviderAnthropic:  &fakeProvider{},
			providers.ProviderOpenRouter: &fakeProvider{proxyResponse: openRouterResp},
		}),
		nil,
		store,
		false,
		providers.ProviderAnthropic,
		"claude-haiku-4-5",
		nil), hmm.ServingPorts()).
		WithSubAgentOverride(providers.ProviderOpenRouter, "local/qwen3-coder")

	ctx := authedCtx(uuid.New().String())
	rec := httptest.NewRecorder()
	httpReq := httptest.NewRequestWithContext(t.Context(), http.MethodPost, "/v1/messages", strings.NewReader(""))
	require.NoError(t, svc.ProxyMessages(ctx, []byte(exploreBody), rec, httpReq))

	assert.Equal(t, 0, fr.routeCalls, "sub-agent override must bypass the cluster scorer")
	assert.Equal(t, "local/qwen3-coder", rec.Header().Get(requestcontext.HeaderRouterModel))
	assert.Equal(t, providers.ProviderOpenRouter, rec.Header().Get(requestcontext.HeaderRouterProvider))
	assert.NotEqual(t, "claude-haiku-4-5", rec.Header().Get(requestcontext.HeaderRouterModel),
		"must not fall back to the shared hardPinProvider/hardPinModel pair")
}

// A configured sub-agent override must not touch MainLoop/ToolResult turns —
// only SubAgentDispatch is affected.
func TestService_HardPin_SubAgentOverrideLeavesMainLoopUnaffected(t *testing.T) {
	store := newFakePinStore()
	fr := &fakeRouter{decision: router.Decision{Provider: "anthropic", Model: "claude-opus-4-7", Reason: "cluster"}}
	svc := proxy.WithStrategyPorts(proxy.NewService(
		fr,
		dispatch.NewClients(map[string]providers.Client{
			providers.ProviderAnthropic:  &fakeProvider{},
			providers.ProviderOpenRouter: &fakeProvider{},
		}),
		nil,
		store,
		false,
		providers.ProviderAnthropic,
		"claude-haiku-4-5",
		nil), hmm.ServingPorts()).
		WithSubAgentOverride(providers.ProviderOpenRouter, "local/qwen3-coder")

	ctx := authedCtx(uuid.New().String())
	rec := httptest.NewRecorder()
	httpReq := httptest.NewRequestWithContext(t.Context(), http.MethodPost, "/v1/messages", strings.NewReader(""))
	require.NoError(t, svc.ProxyMessages(ctx, []byte(pinTestBody), rec, httpReq))

	assert.Equal(t, 1, fr.routeCalls, "main-loop turn must still go through the cluster scorer")
	assert.Equal(t, "claude-opus-4-7", rec.Header().Get(requestcontext.HeaderRouterModel))
}

// Without WithSubAgentOverride, behavior must be identical to before this
// knob existed: sub-agent turns use the shared hard-pin pair per hardPinExplore.
func TestService_HardPin_NoSubAgentOverrideUsesSharedHardPin(t *testing.T) {
	store := newFakePinStore()
	fr := &fakeRouter{decision: router.Decision{Provider: "anthropic", Model: "claude-opus-4-7", Reason: "cluster"}}
	svc := proxy.WithStrategyPorts(proxy.NewService(
		fr,
		dispatch.NewClients(map[string]providers.Client{providers.ProviderAnthropic: &fakeProvider{}}),
		nil,
		store,
		true,
		providers.ProviderAnthropic,
		"claude-haiku-4-5",
		nil), hmm.ServingPorts())

	// The legacy hardPinExplore default only applies to non-HMM strategies.
	ctx := router.WithStrategy(authedCtx(uuid.New().String()), router.Strategy("rl"))
	rec := httptest.NewRecorder()
	httpReq := httptest.NewRequestWithContext(t.Context(), http.MethodPost, "/v1/messages", strings.NewReader(""))
	require.NoError(t, svc.ProxyMessages(ctx, []byte(exploreBody), rec, httpReq))

	assert.Equal(t, 0, fr.routeCalls)
	assert.Equal(t, "claude-haiku-4-5", rec.Header().Get(requestcontext.HeaderRouterModel),
		"must fall back to the shared hardPinProvider/hardPinModel pair")
}

// A partial override (only one of provider/model set) must be treated as
// unconfigured — it must NOT hard-pin a SubAgentDispatch turn when
// hardPinExplore is off, since WithSubAgentOverride documents that either
// field being empty is a no-op.
func TestService_HardPin_PartialSubAgentOverrideFallsThroughToScorer(t *testing.T) {
	store := newFakePinStore()
	fr := &fakeRouter{decision: router.Decision{Provider: "anthropic", Model: "claude-opus-4-7", Reason: "cluster"}}
	svc := proxy.WithStrategyPorts(proxy.NewService(
		fr,
		dispatch.NewClients(map[string]providers.Client{providers.ProviderAnthropic: &fakeProvider{}}),
		nil,
		store,
		false,
		providers.ProviderAnthropic,
		"claude-haiku-4-5",
		nil), hmm.ServingPorts()).
		WithSubAgentOverride("", "nonempty-model") // provider empty: incomplete override

	ctx := authedCtx(uuid.New().String())
	rec := httptest.NewRecorder()
	httpReq := httptest.NewRequestWithContext(t.Context(), http.MethodPost, "/v1/messages", strings.NewReader(""))
	require.NoError(t, svc.ProxyMessages(ctx, []byte(exploreBody), rec, httpReq))

	assert.Equal(t, 1, fr.routeCalls, "incomplete override must not hard-pin; scorer must run")
	assert.Equal(t, "claude-opus-4-7", rec.Header().Get(requestcontext.HeaderRouterModel))
}

// An explicit sub-agent override is Go-owned dispatch policy and applies under
// the HMM strategy too; the sidecar no longer has a sub-agent path of its own.
func TestService_HardPin_SubAgentOverrideAppliesUnderHMMStrategy(t *testing.T) {
	store := newFakePinStore()
	fr := &fakeRouter{decision: router.Decision{
		Provider: providers.ProviderAnthropic,
		Model:    "claude-opus-4-7",
		Reason:   "hmm_policy:classifier_select(label=medium)",
		Metadata: &router.RoutingMetadata{Strategy: string(router.StrategyHMM)},
	}}
	openRouterResp := func(w http.ResponseWriter) {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusOK)
		_, _ = io.WriteString(w, `{"id":"chatcmpl_1","object":"chat.completion","choices":[{"index":0,"message":{"role":"assistant","content":"ok"},"finish_reason":"stop"}]}`)
	}
	svc := proxy.WithStrategyPorts(proxy.NewService(
		fr,
		dispatch.NewClients(map[string]providers.Client{
			providers.ProviderAnthropic:  &fakeProvider{},
			providers.ProviderOpenRouter: &fakeProvider{proxyResponse: openRouterResp},
		}),
		nil,
		store,
		false,
		providers.ProviderAnthropic,
		"claude-haiku-4-5",
		nil), hmm.ServingPorts()).
		WithSubAgentOverride(providers.ProviderOpenRouter, "local/qwen3-coder").WithHMMRouter(fr)

	ctx := router.WithStrategy(authedCtx(uuid.New().String()), router.StrategyHMM)
	rec := httptest.NewRecorder()
	httpReq := httptest.NewRequestWithContext(t.Context(), http.MethodPost, "/v1/messages", strings.NewReader(""))
	require.NoError(t, svc.ProxyMessages(ctx, []byte(exploreBody), rec, httpReq))

	assert.Equal(t, 0, fr.routeCalls, "sub-agent override must bypass the HMM classifier")
	assert.Equal(t, "local/qwen3-coder", rec.Header().Get(requestcontext.HeaderRouterModel))
	assert.Equal(t, providers.ProviderOpenRouter, rec.Header().Get(requestcontext.HeaderRouterProvider))
}

// Without a hard pin or override, an HMM sub-agent turn is classified like any
// other turn: turn 0 of a sub-agent gets no forced cluster.
func TestService_HMMStrategy_SubAgentTurnIsClassifiedWithoutOverride(t *testing.T) {
	store := newFakePinStore()
	fr := &fakeRouter{decision: router.Decision{
		Provider: providers.ProviderAnthropic,
		Model:    "claude-opus-4-7",
		Reason:   "hmm_policy:classifier_select(label=medium)",
		Metadata: &router.RoutingMetadata{Strategy: string(router.StrategyHMM)},
	}}
	svc := proxy.WithStrategyPorts(proxy.NewService(
		fr,
		dispatch.NewClients(map[string]providers.Client{providers.ProviderAnthropic: &fakeProvider{}}),
		nil,
		store,
		false,
		providers.ProviderAnthropic,
		"claude-haiku-4-5",
		nil), hmm.ServingPorts()).
		WithHMMRouter(fr)

	ctx := router.WithStrategy(authedCtx(uuid.New().String()), router.StrategyHMM)
	rec := httptest.NewRecorder()
	httpReq := httptest.NewRequestWithContext(t.Context(), http.MethodPost, "/v1/messages", strings.NewReader(""))
	require.NoError(t, svc.ProxyMessages(ctx, []byte(exploreBody), rec, httpReq))

	assert.Equal(t, 1, fr.routeCalls, "sub-agent turn must go through the classifier")
	assert.Equal(t, "claude-opus-4-7", rec.Header().Get(requestcontext.HeaderRouterModel))
}

// A sub-agent override naming a provider the request isn't eligible for
// (BYOK-only, no deployment key for that provider) must fail closed rather
// than silently dispatch to a provider without credentials.
func TestService_HardPin_SubAgentOverrideIneligibleProviderErrors(t *testing.T) {
	store := newFakePinStore()
	fr := &fakeRouter{decision: router.Decision{Provider: "anthropic", Model: "claude-opus-4-7", Reason: "cluster"}}
	svc := proxy.WithStrategyPorts(proxy.NewService(
		fr,

		dispatch.NewClients(map[string]providers.Client{providers.ProviderAnthropic: &fakeProvider{}}),
		nil,
		store,
		false,
		providers.ProviderAnthropic,
		"claude-haiku-4-5",
		nil), hmm.ServingPorts()).
		WithSubAgentOverride(providers.ProviderOpenRouter, "local/qwen3-coder")

	ctx := authedCtx(uuid.New().String())
	rec := httptest.NewRecorder()
	httpReq := httptest.NewRequestWithContext(t.Context(), http.MethodPost, "/v1/messages", strings.NewReader(""))
	err := svc.ProxyMessages(ctx, []byte(exploreBody), rec, httpReq)

	require.Error(t, err)
	assert.ErrorIs(t, err, router.ErrNoEligibleProvider)
}

// OpenAI ingress: same Stage 1 path via ProxyOpenAIChatCompletion.

const openAIPinTestBody = `{
	"model":"gpt-4o",
	"messages":[
		{"role":"system","content":"You are helpful."},
		{"role":"user","content":"original prompt"}
	]
}`

func newOpenAIPinSvc(fr *fakeRouter, store *fakePinStore) *proxy.Service {
	return proxy.WithStrategyPorts(proxy.NewService(
		fr,
		dispatch.NewClients(map[string]providers.Client{
			providers.ProviderAnthropic: &fakeProvider{},
			providers.ProviderOpenAI:    &fakeProvider{},
		}),
		nil, store,
		false, providers.ProviderAnthropic, "claude-haiku-4-5",
		nil), hmm.ServingPorts())

}

// OpenAI ingress: Tier-2 pin hit keeps the pinned model under the
// planner (no prior-turn usage → stay).
func TestService_SessionPin_OpenAI_PostgresHitKeepsPinnedModel(t *testing.T) {
	store := newFakePinStore()
	store.hasPin = true
	store.pin = sessionpin.Pin{
		Provider:      providers.ProviderOpenAI,
		Model:         "gpt-5",
		Reason:        "cluster:v0.2",
		PinnedUntil:   time.Now().Add(30 * time.Minute),
		FirstPinnedAt: time.Now().Add(-5 * time.Minute),
	}
	fr := &fakeRouter{decision: router.Decision{Provider: providers.ProviderOpenAI, Model: "gpt-4o", Reason: "cluster:v0.2"}}
	svc := newOpenAIPinSvc(fr, store)

	ctx := authedCtx(uuid.New().String())
	rec := httptest.NewRecorder()
	httpReq := httptest.NewRequestWithContext(t.Context(), http.MethodPost, "/v1/chat/completions", strings.NewReader(""))
	require.NoError(t, svc.ProxyOpenAIChatCompletion(ctx, []byte(openAIPinTestBody), rec, httpReq))

	assert.Equal(t, 1, fr.routeCalls, "scorer runs every MainLoop turn under the planner")
	assert.Equal(t, "gpt-5", rec.Header().Get(requestcontext.HeaderRouterModel))
	waitForUpsert(t, store)
}

func TestService_SessionPin_OpenAI_FreshRouteCreatesPin(t *testing.T) {
	store := newFakePinStore()
	fr := &fakeRouter{decision: router.Decision{Provider: providers.ProviderOpenAI, Model: "gpt-4o", Reason: "fresh"}}
	svc := newOpenAIPinSvc(fr, store)

	ctx := authedCtx(uuid.New().String())
	rec := httptest.NewRecorder()
	httpReq := httptest.NewRequestWithContext(t.Context(), http.MethodPost, "/v1/chat/completions", strings.NewReader(""))
	require.NoError(t, svc.ProxyOpenAIChatCompletion(ctx, []byte(openAIPinTestBody), rec, httpReq))

	assert.Equal(t, 1, fr.routeCalls, "first turn must route fresh")
	waitForUpsert(t, store)
	require.Len(t, store.upserts, 1)
	assert.Equal(t, providers.ProviderOpenAI, store.upserts[0].Provider)
	assert.Equal(t, "gpt-4o", store.upserts[0].Model)
}

func TestService_SessionPin_AgentForceModelCommandContinuesOnForcedModel(t *testing.T) {
	const body = `{
		"model":"claude-opus-4-7",
		"messages":[
			{"role":"user","content":"analyze usage"},
			{"role":"assistant","content":[
				{"type":"tool_use","id":"toolu_skill","name":"Skill","input":{"skill":"fm","args":"opus"}}
			]},
			{"role":"user","content":[
				{"type":"tool_result","tool_use_id":"toolu_skill","content":"Launching skill: fm"},
				{"type":"text","text":"/force-model opus"}
			]}
		]
	}`
	store := newFakePinStore()
	store.persistUpserts = true
	store.hasPin = true
	store.pin = sessionpin.Pin{
		Provider: providers.ProviderOpenAI, Model: "gpt-5.5", Reason: "cluster:v0.2",
		PinnedUntil: time.Now().Add(time.Hour),
	}
	fr := &fakeRouter{decision: router.Decision{Provider: providers.ProviderAnthropic, Model: "claude-opus-5-6", Reason: translate.ReasonUserForceModel}}
	svc := newOpenAIPinSvc(fr, store)

	ctx := authedCtx(uuid.New().String())
	rec := httptest.NewRecorder()
	httpReq := httptest.NewRequestWithContext(t.Context(), http.MethodPost, "/v1/messages", strings.NewReader(""))
	require.NoError(t, svc.ProxyMessages(ctx, []byte(body), rec, httpReq))

	assert.Equal(t, 0, fr.routeCalls, "the newly forced pin must bypass automatic routing")
	assert.Equal(t, "claude-opus-5-6", rec.Header().Get(requestcontext.HeaderRouterModel))
	assert.NotContains(t, rec.Body.String(), "force-model applied", "only a user-issued command gets a synthetic acknowledgment")
	require.NotEmpty(t, store.upserts)
	assert.Equal(t, "claude-opus-5-6", store.upserts[0].Model)
	assert.Equal(t, translate.ReasonUserForceModel, store.upserts[0].Reason)
}

func TestService_SessionPin_OpenAI_AgentForceModelCommandContinuesOnForcedModel(t *testing.T) {
	const body = `{
		"model":"gpt-4o",
		"messages":[
			{"role":"user","content":"analyze usage"},
			{"role":"assistant","tool_calls":[{
				"id":"call_skill","type":"function",
				"function":{"name":"Skill","arguments":"{\"skill\":\"fm\"}"}
			}]},
			{"role":"tool","tool_call_id":"call_skill","content":"/force-model gpt-5"}
		]
	}`
	store := newFakePinStore()
	store.persistUpserts = true
	store.hasPin = true
	store.pin = sessionpin.Pin{
		Provider: providers.ProviderOpenAI, Model: "gpt-4o", Reason: "cluster:v0.2",
		PinnedUntil: time.Now().Add(time.Hour),
	}
	fr := &fakeRouter{decision: router.Decision{Provider: providers.ProviderOpenAI, Model: "gpt-5", Reason: translate.ReasonUserForceModel}}
	svc := newOpenAIPinSvc(fr, store)

	ctx := authedCtx(uuid.New().String())
	rec := httptest.NewRecorder()
	httpReq := httptest.NewRequestWithContext(t.Context(), http.MethodPost, "/v1/chat/completions", strings.NewReader(""))
	require.NoError(t, svc.ProxyOpenAIChatCompletion(ctx, []byte(body), rec, httpReq))

	assert.Equal(t, 0, fr.routeCalls, "the newly forced pin must bypass automatic routing")
	assert.Equal(t, "gpt-5", rec.Header().Get(requestcontext.HeaderRouterModel))
	assert.NotContains(t, rec.Body.String(), "force-model applied", "only a user-issued command gets a synthetic acknowledgment")
	require.NotEmpty(t, store.upserts)
	assert.Equal(t, "gpt-5", store.upserts[0].Model)
	assert.Equal(t, translate.ReasonUserForceModel, store.upserts[0].Reason)
}

func TestService_SessionPin_OpenAI_ForceModelCommandSetsPin(t *testing.T) {
	const forceBody = `{
		"model":"gpt-4o",
		"messages":[
			{"role":"system","content":"You are helpful."},
			{"role":"user","content":"/force-model gpt-5\nuse this model for now"}
		]
	}`
	store := newFakePinStore()
	store.persistUpserts = true
	fr := &fakeRouter{decision: router.Decision{Provider: providers.ProviderOpenAI, Model: "gpt-4o", Reason: "cluster"}}
	upstream := &fakeProvider{proxyResponse: func(w http.ResponseWriter) {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusOK)
		_, _ = io.WriteString(w, `{"id":"chatcmpl_1","object":"chat.completion","choices":[{"index":0,"message":{"role":"assistant","content":"ok"},"finish_reason":"stop"}]}`)
	}}
	svc := proxy.WithStrategyPorts(proxy.NewService(fr, dispatch.NewClients(map[string]providers.Client{
		providers.ProviderAnthropic: &fakeProvider{},
		providers.ProviderOpenAI:    upstream,
	}), nil, store, false, providers.ProviderAnthropic, "claude-haiku-4-5", nil), hmm.ServingPorts())

	ctx := authedCtx(uuid.New().String())
	rec := httptest.NewRecorder()
	httpReq := httptest.NewRequestWithContext(t.Context(), http.MethodPost, "/v1/chat/completions", strings.NewReader(""))
	require.NoError(t, svc.ProxyOpenAIChatCompletion(ctx, []byte(forceBody), rec, httpReq))

	assert.Equal(t, 0, fr.routeCalls, "the next-line prompt continues on the forced pin, not the scorer")
	require.NotEmpty(t, store.upserts)
	forced := store.upserts[0]
	assert.Equal(t, routingpolicy.ForceModelSessionRole, forced.Role)
	assert.Equal(t, "gpt-5", forced.Model)
	assert.Equal(t, providers.ProviderOpenAI, forced.Provider)
	assert.Equal(t, translate.ReasonUserForceModel, forced.Reason)
	require.Len(t, upstream.proxyBodies, 1, "docs/CONFIGURATION.md: the prompt on the next line is served in the same turn")
	served := string(upstream.proxyBodies[0])
	assert.Contains(t, served, "gpt-5")
	assert.Contains(t, served, "use this model for now",
		"the command line is stripped and the prompt is what the model sees")
	assert.NotContains(t, served, "/force-model", "the command line itself never reaches the model")
}

func TestService_SessionPin_OpenAI_ForceModelCommandWithoutPromptOnlyAcknowledges(t *testing.T) {
	const forceBody = `{
		"model":"gpt-4o",
		"messages":[
			{"role":"system","content":"You are helpful."},
			{"role":"user","content":"/force-model gpt-5"}
		]
	}`
	store := newFakePinStore()
	fr := &fakeRouter{decision: router.Decision{Provider: providers.ProviderOpenAI, Model: "gpt-4o", Reason: "cluster"}}
	svc := newOpenAIPinSvc(fr, store)

	ctx := authedCtx(uuid.New().String())
	rec := httptest.NewRecorder()
	httpReq := httptest.NewRequestWithContext(t.Context(), http.MethodPost, "/v1/chat/completions", strings.NewReader(""))
	require.NoError(t, svc.ProxyOpenAIChatCompletion(ctx, []byte(forceBody), rec, httpReq))

	assert.Equal(t, 0, fr.routeCalls, "a bare force-model command still short-circuits routing")
	require.Len(t, store.upserts, 1)
	assert.Equal(t, routingpolicy.ForceModelSessionRole, store.upserts[0].Role)
	assert.Equal(t, "gpt-5", store.upserts[0].Model)
	assert.Equal(t, providers.ProviderOpenAI, store.upserts[0].Provider)
	assert.Equal(t, translate.ReasonUserForceModel, store.upserts[0].Reason)
	var resp map[string]any
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &resp))
	assert.Equal(t, "chat.completion", resp["object"])
	choices, ok := resp["choices"].([]any)
	require.True(t, ok)
	require.NotEmpty(t, choices)
	first, ok := choices[0].(map[string]any)
	require.True(t, ok)
	msg, ok := first["message"].(map[string]any)
	require.True(t, ok)
	content, _ := msg["content"].(string)
	assert.Contains(t, content, "force-model applied: gpt-5")
}

func TestService_SessionPin_OpenAIResponses_OpenCodeForceModelCommandFromToolOutput(t *testing.T) {
	const forceBody = `{
		"model":"auto",
		"input":[
			{"type":"function_call","call_id":"call-1","name":"bash","arguments":"{}"},
			{"type":"function_call_output","call_id":"call-1","output":"/force-model gpt-5"}
		]
	}`
	store := newFakePinStore()
	fr := &fakeRouter{decision: router.Decision{Provider: providers.ProviderOpenAI, Model: "gpt-4o", Reason: "cluster"}}
	openAIProvider := &fakeProvider{proxyResponse: func(w http.ResponseWriter) {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusOK)
		_, _ = io.WriteString(w, `{"id":"chatcmpl_1","object":"chat.completion","choices":[{"index":0,"message":{"role":"assistant","content":"ok"},"finish_reason":"stop"}]}`)
	}}
	svc := proxy.WithStrategyPorts(proxy.NewService(fr, dispatch.NewClients(map[string]providers.Client{
		providers.ProviderAnthropic: &fakeProvider{},
		providers.ProviderOpenAI:    openAIProvider,
	}), nil, store, false, providers.ProviderAnthropic, "claude-haiku-4-5", nil), hmm.ServingPorts())

	ctx := context.WithValue(authedCtx(uuid.New().String()), proxy.ClientIdentityContextKey{}, requestcontext.ClientIdentity{ClientApp: requestcontext.ClientAppOpencode})
	rec := httptest.NewRecorder()
	httpReq := httptest.NewRequestWithContext(t.Context(), http.MethodPost, "/v1/responses", strings.NewReader(""))
	require.NoError(t, svc.ProxyOpenAIResponses(ctx, []byte(forceBody), rec, httpReq))

	assert.Equal(t, 0, fr.routeCalls, "force-model command must bypass fresh routing")
	require.NotEmpty(t, store.upserts)
	assert.Equal(t, "gpt-5", store.upserts[0].Model)
	assert.Equal(t, providers.ProviderOpenAI, store.upserts[0].Provider)
	assert.Equal(t, "gpt-5", rec.Header().Get(requestcontext.HeaderRouterModel))
	assert.Contains(t, rec.Body.String(), "ok")
}

// On /v1/responses the router forwards the client's own Responses body, so
// the command line must be stripped from that body too, not only from the
// translated copy, before the next-line prompt continues on the pinned model.
func TestService_SessionPin_OpenAIResponses_ForceModelNextLinePromptStripsCommand(t *testing.T) {
	for name, input := range map[string]string{
		"string input":  `"/force-model gpt-5\nsummarise the diff"`,
		"message input": `[{"type":"message","role":"user","content":[{"type":"input_text","text":"/force-model gpt-5\nsummarise the diff"}]}]`,
	} {
		t.Run(name, func(t *testing.T) {
			store := newFakePinStore()
			store.persistUpserts = true
			fr := &fakeRouter{decision: router.Decision{Provider: providers.ProviderOpenAI, Model: "gpt-4o", Reason: "cluster"}}
			openAIProvider := &fakeProvider{proxyResponse: func(w http.ResponseWriter) {
				w.Header().Set("Content-Type", "application/json")
				w.WriteHeader(http.StatusOK)
				_, _ = io.WriteString(w, `{"id":"resp_1","object":"response","status":"completed","model":"gpt-5","output":[{"type":"message","role":"assistant","content":[{"type":"output_text","text":"ok"}]}]}`)
			}}
			svc := proxy.WithStrategyPorts(proxy.NewService(fr, dispatch.NewClients(map[string]providers.Client{
				providers.ProviderAnthropic: &fakeProvider{},
				providers.ProviderOpenAI:    openAIProvider,
			}), nil, store, false, providers.ProviderAnthropic, "claude-haiku-4-5", nil), hmm.ServingPorts())

			rec := httptest.NewRecorder()
			httpReq := httptest.NewRequestWithContext(t.Context(), http.MethodPost, "/v1/responses", strings.NewReader(""))
			require.NoError(t, svc.ProxyOpenAIResponses(authedCtx(uuid.New().String()), []byte(`{"model":"auto","input":`+input+`}`), rec, httpReq))

			assert.Equal(t, 0, fr.routeCalls)
			require.Len(t, openAIProvider.proxyBodies, 1, "the next-line prompt is served in the same turn")
			served := string(openAIProvider.proxyBodies[0])
			assert.Contains(t, served, "summarise the diff")
			assert.NotContains(t, served, "/force-model", "the command line never reaches the model")
		})
	}
}

func TestService_SessionPin_OpenAI_UnforceModelCommandClearsPin(t *testing.T) {
	const unforceBody = `{
		"model":"gpt-4o",
		"messages":[
			{"role":"system","content":"You are helpful."},
			{"role":"user","content":"/unforce-model"}
		]
	}`
	store := newFakePinStore()
	fr := &fakeRouter{decision: router.Decision{Provider: providers.ProviderOpenAI, Model: "gpt-4o", Reason: "cluster"}}
	svc := newOpenAIPinSvc(fr, store)

	ctx := authedCtx(uuid.New().String())
	rec := httptest.NewRecorder()
	httpReq := httptest.NewRequestWithContext(t.Context(), http.MethodPost, "/v1/chat/completions", strings.NewReader(""))
	require.NoError(t, svc.ProxyOpenAIChatCompletion(ctx, []byte(unforceBody), rec, httpReq))

	assert.Equal(t, 0, fr.routeCalls, "unforce-model command must short-circuit routing")
	require.Len(t, store.upserts, 1)
	assert.Equal(t, "user_unforced", store.upserts[0].Reason)
	assert.Empty(t, store.upserts[0].Provider)
	assert.Empty(t, store.upserts[0].Model)
	var resp map[string]any
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &resp))
	assert.Equal(t, "chat.completion", resp["object"])
	choices, ok := resp["choices"].([]any)
	require.True(t, ok)
	require.NotEmpty(t, choices)
	first, ok := choices[0].(map[string]any)
	require.True(t, ok)
	msg, ok := first["message"].(map[string]any)
	require.True(t, ok)
	content, _ := msg["content"].(string)
	assert.Contains(t, content, "force-model cleared")
}

func TestService_SessionPin_OpenAI_ForceModelCommandStreamShape(t *testing.T) {
	const forceStreamBody = `{
		"model":"gpt-4o",
		"stream":true,
		"messages":[
			{"role":"user","content":"/force-model gpt-5"}
		]
	}`
	store := newFakePinStore()
	fr := &fakeRouter{decision: router.Decision{Provider: providers.ProviderOpenAI, Model: "gpt-4o", Reason: "cluster"}}
	svc := newOpenAIPinSvc(fr, store)

	ctx := authedCtx(uuid.New().String())
	rec := httptest.NewRecorder()
	httpReq := httptest.NewRequestWithContext(t.Context(), http.MethodPost, "/v1/chat/completions", strings.NewReader(""))
	require.NoError(t, svc.ProxyOpenAIChatCompletion(ctx, []byte(forceStreamBody), rec, httpReq))

	assert.Equal(t, "text/event-stream", rec.Header().Get("Content-Type"))
	body := rec.Body.String()
	assert.Contains(t, body, `"object":"chat.completion.chunk"`)
	assert.Contains(t, body, "data: [DONE]")
	assert.NotContains(t, body, `"type":"message"`, "must not emit Anthropic wire format on OpenAI ingress")
}

func TestService_SessionPin_OpenAI_ToolResultShortCircuit(t *testing.T) {
	// Kill switch OFF: pinned tool_result reuses the pin verbatim (legacy #82 path).
	// Default (scorer runs) is covered by turnloop_test.go.
	const toolResultBody = `{
		"model":"gpt-4o",
		"messages":[
			{"role":"system","content":"You are helpful."},
			{"role":"user","content":"original prompt"},
			{"role":"assistant","content":null,"tool_calls":[{"id":"t1","type":"function","function":{"name":"Bash","arguments":"{}"}}]},
			{"role":"tool","tool_call_id":"t1","content":"ls output"}
		]
	}`
	store := newFakePinStore()
	store.hasPin = true
	store.pin = sessionpin.Pin{
		Provider:    providers.ProviderOpenAI,
		Model:       "gpt-5",
		Reason:      "cluster:v0.2",
		PinnedUntil: time.Now().Add(30 * time.Minute),
	}
	fr := &fakeRouter{decision: router.Decision{Provider: providers.ProviderOpenAI, Model: "gpt-4o", Reason: "fresh"}}
	svc := newOpenAIPinSvc(fr, store).EditContinuityConfig(func(c *continuity.Config) { c.ScoreToolResultTurns = false })

	ctx := authedCtx(uuid.New().String())
	rec := httptest.NewRecorder()
	httpReq := httptest.NewRequestWithContext(t.Context(), http.MethodPost, "/v1/chat/completions", strings.NewReader(""))
	require.NoError(t, svc.ProxyOpenAIChatCompletion(ctx, []byte(toolResultBody), rec, httpReq))

	assert.Equal(t, 0, fr.routeCalls, "disabled tool-result scoring must not re-run the scorer")
	assert.Equal(t, "gpt-5", rec.Header().Get(requestcontext.HeaderRouterModel))
}

// newOpenAIHardPinSvc keeps the hard-pin target on OpenAI so the path stays
// same-format (cross-format translation needs a real response body).
func newOpenAIHardPinSvc(fr *fakeRouter, store *fakePinStore, hardPinExplore bool) *proxy.Service {
	return proxy.WithStrategyPorts(proxy.NewService(
		fr,
		dispatch.NewClients(map[string]providers.Client{
			providers.ProviderAnthropic: &fakeProvider{},
			providers.ProviderOpenAI:    &fakeProvider{},
		}),
		nil, store,
		hardPinExplore,
		providers.ProviderOpenAI,
		"gpt-4o-mini",
		nil), hmm.ServingPorts())

}

// Regression guard: Claude Code's compaction phrase is Claude-Code-only, but
// pre-fix the detector matched it on any wire format, so Codex's flattened
// `instructions` field could hard-pin every turn to the cheap model.
// Compaction detection is now gated on Anthropic format only.
func TestService_OpenAI_CompactionPhraseDoesNotHardPin(t *testing.T) {
	const compactionOpenAIBody = `{
		"model":"gpt-4o",
		"messages":[
			{"role":"system","content":"Your task is to create a detailed summary of the conversation so far."},
			{"role":"user","content":"go"}
		]
	}`
	store := newFakePinStore()
	fr := &fakeRouter{decision: router.Decision{Provider: providers.ProviderOpenAI, Model: "gpt-4o", Reason: "cluster"}}
	svc := newOpenAIHardPinSvc(fr, store, false)

	ctx := authedCtx(uuid.New().String())
	rec := httptest.NewRecorder()
	httpReq := httptest.NewRequestWithContext(t.Context(), http.MethodPost, "/v1/chat/completions", strings.NewReader(""))
	require.NoError(t, svc.ProxyOpenAIChatCompletion(ctx, []byte(compactionOpenAIBody), rec, httpReq))

	assert.Equal(t, 1, fr.routeCalls, "OpenAI body must run the scorer, not hard-pin")
	assert.Equal(t, "gpt-4o", rec.Header().Get(requestcontext.HeaderRouterModel))
}

func TestService_HardPin_OpenAI_SubAgentHeaderHintRoutesToHardPin(t *testing.T) {
	store := newFakePinStore()
	fr := &fakeRouter{decision: router.Decision{Provider: providers.ProviderOpenAI, Model: "gpt-4o", Reason: "cluster"}}
	svc := newOpenAIHardPinSvc(fr, store, true)

	// The legacy hardPinExplore default only applies to non-HMM strategies.
	ctx := router.WithStrategy(authedCtx(uuid.New().String()), router.Strategy("rl"))
	rec := httptest.NewRecorder()
	httpReq := httptest.NewRequestWithContext(t.Context(), http.MethodPost, "/v1/chat/completions", strings.NewReader(""))
	httpReq.Header.Set("x-weave-subagent-type", "Explore")
	require.NoError(t, svc.ProxyOpenAIChatCompletion(ctx, []byte(openAIPinTestBody), rec, httpReq))

	assert.Equal(t, 0, fr.routeCalls, "x-weave-subagent-type must trigger Explore hard-pin")
	assert.Equal(t, "gpt-4o-mini", rec.Header().Get(requestcontext.HeaderRouterModel))
}

// Regression guard (PR #100): ROUTER_HARD_PIN_MODEL must win over the
// requested-model tier ceiling instead of being silently clamped down.
func TestService_HardPin_BypassesTierCeiling(t *testing.T) {
	store := newFakePinStore()
	fr := &fakeRouter{decision: router.Decision{Provider: providers.ProviderAnthropic, Model: "claude-opus-4-7", Reason: "cluster:v0.37"}}

	// Hard-pin is opus; inbound model is haiku — hard pin wins regardless.
	svc := proxy.WithStrategyPorts(proxy.NewService(
		fr,
		dispatch.NewClients(map[string]providers.Client{providers.ProviderAnthropic: &fakeProvider{}}),
		nil,
		store,
		false,
		providers.ProviderAnthropic,
		"claude-opus-4-7",
		nil), hmm.ServingPorts())

	ctx := authedCtx(uuid.New().String())
	rec := httptest.NewRecorder()
	httpReq := httptest.NewRequestWithContext(t.Context(), http.MethodPost, "/v1/messages", strings.NewReader(""))
	// Haiku-requesting body with the compaction system marker → hard-pin
	// triggers; tier ceiling is Low but hard-pin must bypass it.
	body := `{"model":"claude-haiku-4-5","system":"Your task is to create a detailed summary of the conversation so far.","messages":[{"role":"user","content":"go"}]}`
	require.NoError(t, svc.ProxyMessages(ctx, []byte(body), rec, httpReq))

	assert.Equal(t, "claude-opus-4-7", rec.Header().Get(requestcontext.HeaderRouterModel), "operator hard-pin must win over the tier ceiling")
}

// haikuClampBody requests haiku (Low); scorer returns opus (High) — router
// honors the upgrade instead of downgrading to a cheap in-tier model.
const haikuClampBody = `{
	"model":"claude-haiku-4-5",
	"system":"sys",
	"messages":[{"role":"user","content":"summarize this"}]
}`

// Requested tier is a floor on the router's judgement, not a ceiling —
// previously this clamped down to the fastest in-ceiling model.
func TestService_TierClamp_HaikuRequestedHonorsHighScore(t *testing.T) {
	store := newFakePinStore()
	fr := &fakeRouter{decision: router.Decision{Provider: providers.ProviderAnthropic, Model: "claude-opus-4-7", Reason: "cluster:v0.37"}}

	svc := newPinSvc(fr, store)

	ctx := authedCtx(uuid.New().String())
	rec := httptest.NewRecorder()
	httpReq := httptest.NewRequestWithContext(t.Context(), http.MethodPost, "/v1/messages", strings.NewReader(""))
	require.NoError(t, svc.ProxyMessages(ctx, []byte(haikuClampBody), rec, httpReq))

	assert.Equal(t, "claude-opus-4-7", rec.Header().Get(requestcontext.HeaderRouterModel), "haiku-requested hard turn must honor the scorer's Opus upgrade, not clamp down")
}

// TestService_TierClamp_OpusRequestedDecisionPassesThrough confirms an
// opus-requested turn serves the scorer's High pick unchanged.
func TestService_TierClamp_OpusRequestedDecisionPassesThrough(t *testing.T) {
	store := newFakePinStore()
	fr := &fakeRouter{decision: router.Decision{Provider: providers.ProviderAnthropic, Model: "claude-opus-4-7", Reason: "cluster:v0.37"}}

	svc := newPinSvc(fr, store)

	ctx := authedCtx(uuid.New().String())
	rec := httptest.NewRecorder()
	httpReq := httptest.NewRequestWithContext(t.Context(), http.MethodPost, "/v1/messages", strings.NewReader(""))
	require.NoError(t, svc.ProxyMessages(ctx, []byte(pinTestBody), rec, httpReq))

	assert.Equal(t, "claude-opus-4-7", rec.Header().Get(requestcontext.HeaderRouterModel), "scorer's pick must pass through unchanged")
}

// Pin-hit path: a prior opus pin outranks a haiku-requested turn — the
// requested tier no longer downgrades a stronger pin.
func TestService_TierClamp_PinAboveRequestedTierHonored(t *testing.T) {
	store := newFakePinStore()
	store.hasPin = true
	store.pin = sessionpin.Pin{
		Provider:      providers.ProviderAnthropic,
		Model:         "claude-opus-4-7",
		Reason:        "cluster:v0.37",
		PinnedUntil:   time.Now().Add(30 * time.Minute),
		FirstPinnedAt: time.Now().Add(-5 * time.Minute),
	}
	fr := &fakeRouter{decision: router.Decision{Provider: providers.ProviderAnthropic, Model: "claude-opus-4-7", Reason: "cluster:v0.37"}}

	svc := newPinSvc(fr, store)

	ctx := authedCtx(uuid.New().String())
	rec := httptest.NewRecorder()
	httpReq := httptest.NewRequestWithContext(t.Context(), http.MethodPost, "/v1/messages", strings.NewReader(""))
	require.NoError(t, svc.ProxyMessages(ctx, []byte(haikuClampBody), rec, httpReq))

	assert.Equal(t, "claude-opus-4-7", rec.Header().Get(requestcontext.HeaderRouterModel), "pin above the requested tier must be honored, not clamped down")
}

// A user-forced pin is served unchanged with the plain "user_forced" reason.
func TestService_ForcedPin_ReasonStaysUserForced(t *testing.T) {
	store := newFakePinStore()
	store.hasPin = true
	store.pin = sessionpin.Pin{
		Provider:    providers.ProviderAnthropic,
		Model:       "claude-opus-4-7",
		Reason:      translate.ReasonUserForceModel,
		PinnedUntil: time.Now().Add(30 * time.Minute),
	}
	fr := &fakeRouter{decision: router.Decision{Provider: providers.ProviderAnthropic, Model: "claude-opus-4-7", Reason: "cluster:v0.37"}}

	svc := newPinSvc(fr, store)

	ctx := authedCtx(uuid.New().String())
	rec := httptest.NewRecorder()
	httpReq := httptest.NewRequestWithContext(t.Context(), http.MethodPost, "/v1/messages", strings.NewReader(""))
	require.NoError(t, svc.ProxyMessages(ctx, []byte(pinTestBody), rec, httpReq))

	assert.Equal(t, "claude-opus-4-7", rec.Header().Get(requestcontext.HeaderRouterModel))
	assert.Equal(t, translate.ReasonUserForceModel, rec.Header().Get(requestcontext.HeaderRouterDecision), "forced pin keeps the plain user_forced reason")
}

// buildCyclicLoopBody builds a wide re-read cycle (same files re-Read, no
// edits) — enough to trip conversation.DetectCyclicToolCallLoop.
func buildCyclicLoopBody(t *testing.T, nFiles, total int) []byte {
	t.Helper()
	msgs := []any{map[string]any{"role": "user", "content": "do the task"}}
	for i := 0; i < total; i++ {
		id := "toolu_" + strconv.Itoa(i)
		msgs = append(msgs,
			map[string]any{"role": "assistant", "content": []any{
				map[string]any{"type": "tool_use", "id": id, "name": "Read",
					"input": map[string]any{"file_path": "/app/f" + strconv.Itoa(i%nFiles) + ".go"}},
			}},
			map[string]any{"role": "user", "content": []any{
				map[string]any{"type": "tool_result", "tool_use_id": id, "content": "x"},
			}},
		)
	}
	b, err := json.Marshal(map[string]any{"model": "claude-opus-4-8", "max_tokens": 256, "messages": msgs})
	require.NoError(t, err)
	return b
}

// A user's explicit /force-model choice outranks auto-escalation: a cyclic
// loop must not replace the user_forced pin with opus.
// A forced pin whose provider isn't in EnabledProviders must not be served —
// otherwise the router dispatches to a provider the request has no creds for.
func TestService_UserForcedPin_IneligibleProviderFallsThrough(t *testing.T) {
	store := newFakePinStore()
	store.hasPin = true
	store.pin = sessionpin.Pin{
		Provider:    providers.ProviderOpenAI, // forced provider NOT in EnabledProviders
		Model:       "gpt-5",
		Reason:      translate.ReasonUserForceModel,
		PinnedUntil: time.Now().Add(30 * time.Minute),
	}
	fr := &fakeRouter{decision: router.Decision{Provider: providers.ProviderAnthropic, Model: "claude-haiku-4-5", Reason: "cluster"}}
	// newPinSvc only registers Anthropic, so EnabledProviders == {anthropic}.
	svc := newPinSvc(fr, store)

	ctx := authedCtx(uuid.New().String())
	rec := httptest.NewRecorder()
	httpReq := httptest.NewRequestWithContext(t.Context(), http.MethodPost, "/v1/messages", strings.NewReader(""))
	require.NoError(t, svc.ProxyMessages(ctx, []byte(pinTestBody), rec, httpReq))

	assert.Equal(t, 1, fr.routeCalls, "ineligible-provider forced pin must fall through to the scorer")
	assert.Equal(t, "claude-haiku-4-5", rec.Header().Get(requestcontext.HeaderRouterModel), "must dispatch to the eligible provider, not gpt-5/openai")
}

func TestService_ClaudeOAuthDoesNotRestrictForcedOpenAIPinWithoutSubscriptionOnly(t *testing.T) {
	store := newFakePinStore()
	store.hasPin = true
	store.pin = sessionpin.Pin{
		Provider:    providers.ProviderOpenAI,
		Model:       "gpt-6-luna",
		Reason:      translate.ReasonUserForceModel,
		PinnedUntil: time.Now().Add(30 * time.Minute),
	}
	fr := &fakeRouter{err: errors.New("forced pin must bypass the scorer")}
	openAI := ccTaskToolProvider()
	svc := proxy.WithStrategyPorts(proxy.NewService(fr, dispatch.NewClients(map[string]providers.Client{
		providers.ProviderAnthropic: &fakeProvider{},
		providers.ProviderOpenAI:    openAI,
	}), nil, store, false, providers.ProviderAnthropic, "claude-haiku-4-5", nil), hmm.ServingPorts()).
		WithDeploymentKeyedProviders(map[string]struct{}{
			providers.ProviderAnthropic: {},
			providers.ProviderOpenAI:    {},
		})

	ctx := authedCtx(uuid.New().String())
	rec := httptest.NewRecorder()
	req := httptest.NewRequestWithContext(t.Context(), http.MethodPost, "/v1/messages", strings.NewReader(""))
	req.Header.Set("Authorization", "Bearer sk-ant-oat-abc123")
	require.NoError(t, svc.ProxyMessages(ctx, []byte(ccTaskToolTurnBody), rec, req))

	assert.Zero(t, fr.routeCalls, "Claude OAuth alone must not make an OpenAI force pin ineligible")
	require.Len(t, openAI.proxyBodies, 1)
	assert.Equal(t, "gpt-6-luna", rec.Header().Get(requestcontext.HeaderRouterModel))
	assert.Equal(t, providers.ProviderOpenAI, rec.Header().Get(requestcontext.HeaderRouterProvider))
}

// x-weave-force-model is the headless equivalent of /force-model: it must
// write an immutable user_forced pin for the alias-resolved canonical model.
func TestService_ForceModelHeader_WritesUserForcedPin(t *testing.T) {
	store := newFakePinStore()
	fr := &fakeRouter{decision: router.Decision{Provider: providers.ProviderAnthropic, Model: "claude-haiku-4-5", Reason: "fresh"}}
	svc := newPinSvc(fr, store)

	ctx := authedCtx(uuid.New().String())
	rec := httptest.NewRecorder()
	httpReq := httptest.NewRequestWithContext(t.Context(), http.MethodPost, "/v1/messages", strings.NewReader(""))
	httpReq.Header.Set(requestcontext.ForceModelHeader, "opus")
	require.NoError(t, svc.ProxyMessages(ctx, []byte(pinTestBody), rec, httpReq))

	store.mu.Lock()
	defer store.mu.Unlock()
	var forced *sessionpin.Pin
	for i := range store.upserts {
		if store.upserts[i].Reason == translate.ReasonUserForceModel {
			forced = &store.upserts[i]
			break
		}
	}
	require.NotNil(t, forced, "header must write a user_forced pin upsert")
	assert.Equal(t, "claude-opus-5-6", forced.Model, "alias 'opus' resolves to the canonical id")
	assert.Equal(t, providers.ProviderAnthropic, forced.Provider)
	assert.Equal(t, 0, fr.routeCalls, "a valid force bypasses automatic routing")
	assert.Equal(t, "claude-opus-5-6", rec.Header().Get(requestcontext.HeaderRouterModel))
	assert.Empty(t, rec.Result().Header.Get("x-router-force-model-skipped"))
}

// An unrecognized x-weave-force-model value fails the request: routing on
// regardless would serve a model the caller never asked for while looking to
// them like the force took.
func TestService_ForceModelHeader_UnknownModelRejected(t *testing.T) {
	store := newFakePinStore()
	fr := &fakeRouter{decision: router.Decision{Provider: providers.ProviderAnthropic, Model: "claude-haiku-4-5", Reason: "fresh"}}
	svc := newPinSvc(fr, store)

	ctx := authedCtx(uuid.New().String())
	rec := httptest.NewRecorder()
	httpReq := httptest.NewRequestWithContext(t.Context(), http.MethodPost, "/v1/messages", strings.NewReader(""))
	httpReq.Header.Set(requestcontext.ForceModelHeader, "totally-not-a-model")
	err := svc.ProxyMessages(ctx, []byte(pinTestBody), rec, httpReq)

	require.Error(t, err)
	cls, ok := proxy.ClassifyDispatchError(err)
	require.True(t, ok)
	assert.Equal(t, http.StatusBadRequest, cls.Status)
	assert.Contains(t, cls.Message, "totally-not-a-model")
	assert.Equal(t, 0, fr.routeCalls, "an unservable force must not fall through to the scorer")
	store.mu.Lock()
	defer store.mu.Unlock()
	assert.Empty(t, store.upserts, "a refused force must not write any pin")
}

// Prod 2026-08-26: a gateway-only installation 503'd on utility turns —
// the hard-pin tier never forwarded the key's gateway aliases.
func TestService_HardPin_TitleGen_GatewayExclusive_ResolvesAlias(t *testing.T) {
	const aliasedModel = "claude-haiku-4-5"
	store := newFakePinStore()
	fr := &fakeRouter{decision: router.Decision{Provider: "anthropic", Model: "claude-opus-4-7", Reason: "cluster"}}

	var seen proxy.HardPinRequest
	resolver := func(req proxy.HardPinRequest) (string, string, bool) {
		seen = req
		for model, provs := range req.CustomBindings {
			for _, provider := range provs {
				if _, isGateway := req.GatewayProviders[provider]; isGateway {
					return provider, model, true
				}
			}
		}
		return "", "", false
	}

	providerMap := map[string]providers.Client{
		providers.ProviderOpenAIGateway: &fakeProvider{proxyResponse: func(w http.ResponseWriter) {
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(http.StatusOK)
			_, _ = io.WriteString(w, `{"id":"msg_1","type":"message","role":"assistant","content":[{"type":"text","text":"ok"}],"stop_reason":"end_turn"}`)
		}},
	}
	svc := proxy.WithStrategyPorts(proxy.NewService(
		fr, dispatch.NewClients(providerMap), nil, store, false,
		providers.ProviderAnthropic, "claude-haiku-4-5",
		nil), hmm.ServingPorts()).
		WithByokOnly(true).WithExplicitUtilityHardPin(true).WithHardPinResolver(resolver)

	ctx := authedCtxWithGatewayKey(uuid.New().String(), aliasedModel)
	rec := httptest.NewRecorder()
	httpReq := httptest.NewRequestWithContext(t.Context(), http.MethodPost, "/v1/messages", strings.NewReader(""))
	require.NoError(t, svc.ProxyMessages(ctx, []byte(titleGenBody), rec, httpReq))

	assert.Equal(t, []string{providers.ProviderOpenAIGateway}, seen.CustomBindings[aliasedModel],
		"hard-pin resolver must receive the key's configuration-declared bindings")
	assert.Contains(t, seen.GatewayProviders, providers.ProviderOpenAIGateway)
	assert.Equal(t, aliasedModel, rec.Header().Get(requestcontext.HeaderRouterModel))
}

// A gateway key that aliases nothing is a configuration problem the customer
// can fix, so it must report that rather than "router unavailable".
func TestService_HardPin_TitleGen_GatewayExclusive_NoAliasReportsConfigError(t *testing.T) {
	store := newFakePinStore()
	fr := &fakeRouter{decision: router.Decision{Provider: "anthropic", Model: "claude-opus-4-7", Reason: "cluster"}}

	resolver := func(proxy.HardPinRequest) (string, string, bool) { return "", "", false }

	providerMap := map[string]providers.Client{providers.ProviderOpenAIGateway: &fakeProvider{}}
	svc := proxy.WithStrategyPorts(proxy.NewService(
		fr, dispatch.NewClients(providerMap), nil, store, false,
		providers.ProviderAnthropic, "claude-haiku-4-5",
		nil), hmm.ServingPorts()).
		WithByokOnly(true).WithExplicitUtilityHardPin(true).WithHardPinResolver(resolver)

	ctx := authedCtxWithGatewayKey(uuid.New().String(), "")
	rec := httptest.NewRecorder()
	httpReq := httptest.NewRequestWithContext(t.Context(), http.MethodPost, "/v1/messages", strings.NewReader(""))
	err := svc.ProxyMessages(ctx, []byte(titleGenBody), rec, httpReq)
	require.Error(t, err)
	require.ErrorIs(t, err, policy.ErrGatewayServesNoDeployedModel,
		"gateway-exclusive hard-pin must name the alias list, not report the router unavailable")
	assert.NotErrorIs(t, err, router.ErrRoutingUnavailable)
}

// authedCtxWithGatewayKey attaches an openai_gateway BYOK key, optionally
// aliasing one catalog model onto it.
func authedCtxWithGatewayKey(installationID, aliasedModel string) context.Context {
	key := &auth.ExternalAPIKey{
		InstallationID: installationID,
		Provider:       providers.ProviderOpenAIGateway,
		Plaintext:      []byte("gw-token"),
		BaseURL:        "https://gateway.example.com/v1",
	}
	if aliasedModel != "" {
		key.ModelAliases = map[string]string{aliasedModel: aliasedModel}
	}
	return context.WithValue(authedCtx(installationID), credentials.ExternalAPIKeysContextKey{}, []*auth.ExternalAPIKey{key})
}

// A /force-model pin that names an unavailable provider was silently dropped:
// the turn fell through to the scorer while the user trusted the prior ack.
// The pin must still be dropped (serving it would 401), but now it surfaces.
func TestService_SessionPin_ForcedPinDropped_SurfacesInMarker(t *testing.T) {
	const body = `{"model":"gpt-4o","stream":true,"messages":[{"role":"user","content":"analyze usage"}]}`

	store := newFakePinStore()
	store.hasPin = true
	store.pin = sessionpin.Pin{
		Provider:    providers.ProviderAnthropic,
		Model:       "claude-opus-5",
		Reason:      translate.ReasonUserForceModel,
		PinnedUntil: time.Now().Add(time.Hour),
	}
	// The scorer's fallback pick once the forced pin is dropped.
	fr := &fakeRouter{decision: router.Decision{
		Provider: providers.ProviderOpenAI, Model: "gpt-5.5", Reason: "cluster:v0.2",
	}}
	// Only OpenAI is wired, so the Anthropic-bound forced pin cannot be served.
	openAI := &fakeProvider{proxyResponse: func(w http.ResponseWriter) {
		w.Header().Set("Content-Type", "text/event-stream")
		w.WriteHeader(http.StatusOK)
		for _, frame := range []string{
			`{"type":"response.output_text.delta","output_index":0,"delta":"ok"}`,
			`{"type":"response.completed","response":{"id":"resp_1","status":"completed","output":[{"type":"message","role":"assistant","content":[{"type":"output_text","text":"ok"}]}],"usage":{"input_tokens":3,"output_tokens":1}}}`,
		} {
			_, _ = io.WriteString(w, "data: "+frame+"\n\n")
		}
	}}
	svc := proxy.WithStrategyPorts(proxy.NewService(
		fr,
		dispatch.NewClients(map[string]providers.Client{providers.ProviderOpenAI: openAI}),
		nil, store,
		false, providers.ProviderOpenAI, "gpt-4o-mini",
		nil), hmm.ServingPorts())

	ctx := authedCtx(uuid.New().String())
	rec := httptest.NewRecorder()
	httpReq := httptest.NewRequestWithContext(t.Context(), http.MethodPost, "/v1/chat/completions", strings.NewReader(""))
	httpReq.Header.Set("User-Agent", "codex_cli_rs/0.1.0")
	require.NoError(t, svc.ProxyOpenAIChatCompletion(ctx, []byte(body), rec, httpReq))

	assert.Equal(t, 1, fr.routeCalls, "an unservable forced pin must fall through to routing")
	assert.Equal(t, "gpt-5.5", rec.Header().Get(requestcontext.HeaderRouterModel),
		"the scorer's pick serves the turn")
	assert.Contains(t, rec.Body.String(), "force-model pin could not be served",
		"the dropped pin must be surfaced, not silently swallowed")
	assert.Contains(t, rec.Body.String(), "claude-opus-5",
		"the marker names the pin that was dropped")
}
