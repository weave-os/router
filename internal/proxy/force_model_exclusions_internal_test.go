package proxy

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"weave-os/router/internal/auth"
	"weave-os/router/internal/credentials"
	"weave-os/router/internal/dispatch"
	"weave-os/router/internal/providers"
	"weave-os/router/internal/requestcontext"
	"weave-os/router/internal/router"
	"weave-os/router/internal/router/sessionpin"
	"weave-os/router/internal/router/turntype"
	"weave-os/router/internal/routingpolicy"
	"weave-os/router/internal/translate"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// multiBindingModel is served by Bedrock (primary) and OpenRouter (fallback),
// so excluding one provider must not be enough to refuse a force of it.
const multiBindingModel = "qwen/qwen3-235b-a22b-2507"

func excludedProvidersCtx(names ...string) context.Context {
	return context.WithValue(context.Background(),
		requestcontext.InstallationExcludedProvidersContextKey{}, names)
}

func TestForcedModelBindingHonorsDelegatedScope(t *testing.T) {
	const allowed = "claude-opus-4-8"
	svc := NewService(nil, dispatch.NewClients(nil), nil, nil, false, providers.ProviderAnthropic, allowed, nil).
		WithDeploymentKeyedProviders(keyed(providers.ProviderAnthropic))
	ctx := auth.WithDelegatedSession(t.Context(), &auth.DelegatedSession{AllowedModels: map[string]struct{}{allowed: {}}})
	binding, refusal := svc.forcedModelBinding(ctx, allowed, providers.ProviderAnthropic)
	require.Nil(t, refusal)
	require.Equal(t, providers.ProviderAnthropic, binding)
	_, refusal = svc.forcedModelBinding(ctx, "claude-haiku-4-5", providers.ProviderAnthropic)
	require.ErrorIs(t, refusal, dispatch.ErrDelegatedModelNotAllowed)
}

func keyed(names ...string) map[string]struct{} {
	out := make(map[string]struct{}, len(names))
	for _, n := range names {
		out[n] = struct{}{}
	}
	return out
}

func forceCommandEnv(t *testing.T) *translate.RequestEnvelope {
	t.Helper()
	env, err := translate.ParseAnthropic([]byte(`{
		"model":"claude-opus-4-8",
		"messages":[{"role":"user","content":"hi"}]
	}`))
	require.NoError(t, err)
	return env
}

// TestForceModelCommand_RejectsSoleProviderExcluded: core case — pinning
// would have reported success, then served a different model every turn.
func TestForceModelCommand_RejectsSoleProviderExcluded(t *testing.T) {
	store := &recordingPinStore{}
	svc := withHMMPorts(NewService(nil, dispatch.NewClients(nil), nil, store, false,
		providers.ProviderAnthropic, "claude-haiku-4-5", nil)).
		WithDeploymentKeyedProviders(keyed(providers.ProviderAnthropic))

	env := forceCommandEnv(t)
	rec := httptest.NewRecorder()
	require.NoError(t, (forceModelCommands{s: svc}).handle(
		excludedProvidersCtx(providers.ProviderAnthropic), rec, env,
		translate.ForceModelResult{Model: "opus"}, routingpolicy.SessionTarget{Strategy: router.StrategyFromContext(excludedProvidersCtx(providers.ProviderAnthropic)), InstallationID: uuid.New(), SessionKey: DeriveSessionKey(env, "key-1")},

		DeriveSessionKey(env, "key-1"), 10))

	assert.Empty(t, store.upserts, "a refused force must not write a pin")
	assert.Contains(t, rec.Body.String(), "force-model rejected")
	assert.Contains(t, rec.Body.String(), providers.ProviderAnthropic,
		"the caller must be told which provider is excluded")
}

// TestForceModelCommand_RejectsExcludedModel covers the model-level list, which
// is enforced independently of the provider list.
func TestForceModelCommand_RejectsExcludedModel(t *testing.T) {
	store := &recordingPinStore{}
	svc := withHMMPorts(NewService(nil, dispatch.NewClients(nil), nil, store, false,
		providers.ProviderAnthropic, "claude-haiku-4-5", nil)).
		WithDeploymentKeyedProviders(keyed(providers.ProviderAnthropic))

	ctx := context.WithValue(context.Background(),
		requestcontext.InstallationExcludedModelsContextKey{}, []string{"claude-opus-5-5"})
	env := forceCommandEnv(t)
	rec := httptest.NewRecorder()
	require.NoError(t, (forceModelCommands{s: svc}).handle(ctx, rec, env,
		translate.ForceModelResult{Model: "opus"}, routingpolicy.SessionTarget{Strategy: router.StrategyFromContext(ctx), InstallationID: uuid.New(), SessionKey: DeriveSessionKey(env, "key-1")},

		DeriveSessionKey(env, "key-1"), 10))

	assert.Empty(t, store.upserts, "an excluded model must not be pinned")
	assert.Contains(t, rec.Body.String(), "force-model rejected")
}

// TestForceModelCommand_AllowsWhenOneBindingSurvives guards against over-
// rejecting: a multi-binding model is only refused when every binding is gone.
func TestForceModelCommand_AllowsWhenOneBindingSurvives(t *testing.T) {
	store := &recordingPinStore{}
	svc := withHMMPorts(NewService(nil, dispatch.NewClients(nil), nil, store, false,
		providers.ProviderAnthropic, "claude-haiku-4-5", nil)).
		WithDeploymentKeyedProviders(keyed(providers.ProviderBedrock, providers.ProviderOpenRouter))

	env := forceCommandEnv(t)
	rec := httptest.NewRecorder()
	require.NoError(t, (forceModelCommands{s: svc}).handle(
		excludedProvidersCtx(providers.ProviderOpenRouter), rec, env,
		translate.ForceModelResult{Model: multiBindingModel}, routingpolicy.SessionTarget{Strategy: router.StrategyFromContext(excludedProvidersCtx(providers.ProviderOpenRouter)), InstallationID: uuid.New(), SessionKey: DeriveSessionKey(env, "key-1")},

		DeriveSessionKey(env, "key-1"), 10))

	require.Len(t, store.upserts, 1, "one excluded binding must not refuse the force")
	assert.Equal(t, multiBindingModel, store.upserts[0].Model)
	assert.Contains(t, rec.Body.String(), "force-model applied")
}

// TestForceModelCommand_RejectsWhenEveryBindingExcluded is the case the fence
// was built for, expressed through exclusions alone.
func TestForceModelCommand_RejectsWhenEveryBindingExcluded(t *testing.T) {
	store := &recordingPinStore{}
	svc := withHMMPorts(NewService(nil, dispatch.NewClients(nil), nil, store, false,
		providers.ProviderAnthropic, "claude-haiku-4-5", nil)).
		WithDeploymentKeyedProviders(keyed(providers.ProviderBedrock, providers.ProviderOpenRouter))

	env := forceCommandEnv(t)
	rec := httptest.NewRecorder()
	require.NoError(t, (forceModelCommands{s: svc}).handle(
		excludedProvidersCtx(providers.ProviderBedrock, providers.ProviderOpenRouter),
		rec, env, translate.ForceModelResult{Model: multiBindingModel}, routingpolicy.SessionTarget{Strategy: router.StrategyFromContext(excludedProvidersCtx(providers.ProviderBedrock, providers.ProviderOpenRouter)), InstallationID: uuid.New(), SessionKey: DeriveSessionKey(env, "key-1")},

		DeriveSessionKey(env, "key-1"), 10))

	assert.Empty(t, store.upserts)
	assert.Contains(t, rec.Body.String(), "force-model rejected")
}

// TestForceModelCommand_SessionStrikeOutDoesNotReject keeps transient 529
// evidence from masquerading as operator policy.
func TestForceModelCommand_SessionStrikeOutDoesNotReject(t *testing.T) {
	store := &recordingPinStore{}
	svc := withHMMPorts(NewService(nil, dispatch.NewClients(nil), nil, store, false,
		providers.ProviderAnthropic, "claude-haiku-4-5", nil)).
		WithDeploymentKeyedProviders(keyed(providers.ProviderAnthropic))

	ctx := context.WithValue(context.Background(),
		SessionDisabledProvidersContextKey{}, []string{providers.ProviderAnthropic})
	env := forceCommandEnv(t)
	rec := httptest.NewRecorder()
	require.NoError(t, (forceModelCommands{s: svc, surface: providers.ProviderAnthropic, headers: http.Header{}}).handle(ctx, rec, env,
		translate.ForceModelResult{Model: "opus"}, routingpolicy.SessionTarget{Strategy: router.StrategyFromContext(ctx), InstallationID: uuid.New(), SessionKey: DeriveSessionKey(env, "key-1")},

		DeriveSessionKey(env, "key-1"), 10))

	require.Len(t, store.upserts, 1,
		"a provider struck out for overload is not an exclusion")
}

// TestForceModelHeader_RejectsExcludedModel: the headless path has no synthetic
// response to warn through, so it fails the request instead.
func TestForceModelHeader_RejectsExcludedModel(t *testing.T) {
	store := &recordingPinStore{}
	svc := withHMMPorts(NewService(nil, dispatch.NewClients(nil), nil, store, false,
		providers.ProviderAnthropic, "claude-haiku-4-5", nil)).
		WithDeploymentKeyedProviders(keyed(providers.ProviderAnthropic))

	env := forceCommandEnv(t)
	req, err := http.NewRequestWithContext(t.Context(), http.MethodPost, "/v1/messages", nil)
	require.NoError(t, err)
	req.Header.Set(requestcontext.ForceModelHeader, "opus")

	_, model, forceErr := svc.applyForceModelHeader(
		excludedProvidersCtx(providers.ProviderAnthropic), "", req,
		uuid.New(), DeriveSessionKey(env, "key-1"))

	require.Error(t, forceErr)
	require.ErrorIs(t, forceErr, ErrForcedModelExcluded)
	assert.Empty(t, model)
	assert.Empty(t, store.upserts, "a refused header force must not write a pin")
}

// TestForceModelHeader_UnfencedInstallationUnaffected pins the regression
// boundary: no exclusions means the header behaves exactly as before.
func TestForceModelHeader_UnfencedInstallationUnaffected(t *testing.T) {
	store := &recordingPinStore{}
	svc := withHMMPorts(NewService(nil, dispatch.NewClients(nil), nil, store, false,
		providers.ProviderAnthropic, "claude-haiku-4-5", nil))

	env := forceCommandEnv(t)
	req, err := http.NewRequestWithContext(t.Context(), http.MethodPost, "/v1/messages", nil)
	require.NoError(t, err)
	req.Header.Set(requestcontext.ForceModelHeader, "opus")

	_, model, forceErr := svc.applyForceModelHeader(
		context.Background(), "", req, uuid.New(), DeriveSessionKey(env, "key-1"))

	require.NoError(t, forceErr)
	assert.Equal(t, "claude-opus-5-5", model)
	require.Len(t, store.upserts, 1)
}

// The `:level` suffix must reach the caller's context and returned model spec:
// plan-owned dispatch omits routing knobs, so the returned spec carries the
// effort into req.ForceModel for the same turn.
func TestForceModelHeader_EffortSuffixLandsOnReturnedContext(t *testing.T) {
	store := &recordingPinStore{}
	svc := withHMMPorts(NewService(nil, dispatch.NewClients(nil), nil, store, false,
		providers.ProviderAnthropic, "claude-haiku-4-5", nil))

	env := forceCommandEnv(t)
	req, err := http.NewRequestWithContext(t.Context(), http.MethodPost, "/v1/messages", nil)
	require.NoError(t, err)
	req.Header.Set(requestcontext.ForceModelHeader, "opus:xhigh")

	ctx, model, forceErr := svc.applyForceModelHeader(
		context.Background(), "", req, uuid.New(), DeriveSessionKey(env, "key-1"))

	require.NoError(t, forceErr)
	assert.Equal(t, "claude-opus-5-5:xhigh", model)
	knobs := routingKnobsForRequest(ctx)
	require.NotNil(t, knobs)
	assert.Equal(t, "xhigh", knobs.ForceEffort)
}

// TestTurnLoop_ForcedPinToNewlyExcludedProviderRejects: policy can change
// mid-session; the pre-exclusion pin would otherwise silently re-route.
func TestTurnLoop_ForcedPinToNewlyExcludedProviderRejects(t *testing.T) {
	fr := &tierProbeRouter{available: map[string]struct{}{"claude-haiku-4-5": {}}}
	store := &overwritingPinStore{pin: sessionpin.Pin{
		Provider:    providers.ProviderAnthropic,
		Model:       "claude-opus-5",
		Reason:      translate.ReasonUserForceModel,
		PinnedUntil: routingpolicy.PinNeverExpires,
	}, found: true}
	svc := withHMMPorts(NewService(fr, dispatch.NewClients(nil), nil, store, false,
		providers.ProviderAnthropic, "claude-haiku-4-5", nil)).
		WithDeploymentKeyedProviders(keyed(providers.ProviderAnthropic))

	env := forceCommandEnv(t)
	feats := env.RoutingFeatures()
	_, err := svc.runTurnLoop(
		excludedProvidersCtx(providers.ProviderAnthropic),
		env, feats, testTurnRequest(
			excludedProvidersCtx(providers.ProviderAnthropic), "key-1", uuid.New()),

		"", nil,
		router.Request{RequestedModel: feats.Model})

	require.Error(t, err)
	require.ErrorIs(t, err, ErrForcedModelExcluded)
	assert.Empty(t, fr.captured,
		"the request must fail rather than quietly re-route through the scorer")
}

// TestTurnLoop_AutomaticPinToExcludedProviderStillFallsThrough: only an
// explicit user force fails the request; automatic pins degrade gracefully.
func TestTurnLoop_AutomaticPinToExcludedProviderStillFallsThrough(t *testing.T) {
	fr := &tierProbeRouter{available: map[string]struct{}{"claude-haiku-4-5": {}}}
	store := &overwritingPinStore{pin: sessionpin.Pin{
		Provider:    providers.ProviderAnthropic,
		Model:       "claude-opus-5",
		Reason:      "cluster:v0.2",
		PinnedUntil: time.Now().Add(time.Hour),
	}, found: true}
	svc := withHMMPorts(NewService(fr, dispatch.NewClients(nil), nil, store, false,
		providers.ProviderAnthropic, "claude-haiku-4-5", nil)).
		WithDeploymentKeyedProviders(keyed(providers.ProviderAnthropic))

	env := forceCommandEnv(t)
	feats := env.RoutingFeatures()
	_, err := svc.runTurnLoop(
		excludedProvidersCtx(providers.ProviderAnthropic),
		env, feats, testTurnRequest(
			excludedProvidersCtx(providers.ProviderAnthropic), "key-1", uuid.New()),

		"", nil,
		router.Request{RequestedModel: feats.Model})

	require.NoError(t, err, "an automatic pin must not fail the request")
}

// TestForceModelCommand_AllowsWhenAnotherKeyedBindingServes: excluding one
// provider refuses a force only when no other keyed binding can serve it.
func TestForceModelCommand_AllowsWhenAnotherKeyedBindingServes(t *testing.T) {
	store := &recordingPinStore{}
	svc := withHMMPorts(NewService(nil, dispatch.NewClients(nil), nil, store, false,
		providers.ProviderAnthropic, "claude-haiku-4-5", nil)).
		WithDeploymentKeyedProviders(keyed(
			providers.ProviderAnthropic, providers.ProviderAnthropicGateway))

	env := forceCommandEnv(t)
	rec := httptest.NewRecorder()
	require.NoError(t, (forceModelCommands{s: svc}).handle(
		excludedProvidersCtx(providers.ProviderAnthropic), rec, env,
		translate.ForceModelResult{Model: "opus"}, routingpolicy.SessionTarget{Strategy: router.StrategyFromContext(excludedProvidersCtx(providers.ProviderAnthropic)), InstallationID: uuid.New(), SessionKey: DeriveSessionKey(env, "key-1")},

		DeriveSessionKey(env, "key-1"), 10))

	require.Len(t, store.upserts, 1)
	assert.Contains(t, rec.Body.String(), "force-model applied")
	// Forcing resolves to the primary (excluded) binding, so pinning it
	// verbatim would lose the pin to eligibility on the next turn.
	assert.Equal(t, providers.ProviderAnthropicGateway, store.upserts[0].Provider,
		"the pin must name the permitted binding, not the excluded primary")
}

// TestForceModelCommand_RejectsDeploymentExcludedModel: ROUTER_EXCLUDED_MODELS
// is as authoritative as the per-installation list.
func TestForceModelCommand_RejectsDeploymentExcludedModel(t *testing.T) {
	store := &recordingPinStore{}
	svc := withHMMPorts(NewService(nil, dispatch.NewClients(nil), nil, store, false,
		providers.ProviderAnthropic, "claude-haiku-4-5", nil)).
		WithDeploymentKeyedProviders(keyed(providers.ProviderAnthropic)).
		WithExcludedModelsOverride([]string{"claude-opus-5-5"})

	env := forceCommandEnv(t)
	rec := httptest.NewRecorder()
	require.NoError(t, (forceModelCommands{s: svc}).handle(context.Background(), rec, env,
		translate.ForceModelResult{Model: "opus"}, routingpolicy.SessionTarget{Strategy: router.StrategyFromContext(context.Background()), InstallationID: uuid.New(), SessionKey: DeriveSessionKey(env, "key-1")},

		DeriveSessionKey(env, "key-1"), 10))

	assert.Empty(t, store.upserts, "an env-excluded model must not be pinned")
	assert.Contains(t, rec.Body.String(), "force-model rejected")
}

// TestTurnLoop_ForcedPinFollowsSurvivingBinding: excluding the pinned provider
// must move the pin to a permitted binding, not silently drop it to the scorer.
func TestTurnLoop_ForcedPinFollowsSurvivingBinding(t *testing.T) {
	fr := &tierProbeRouter{available: map[string]struct{}{"claude-haiku-4-5": {}}}
	store := &overwritingPinStore{pin: sessionpin.Pin{
		Provider:    providers.ProviderAnthropic,
		Model:       "claude-opus-5",
		Reason:      translate.ReasonUserForceModel,
		PinnedUntil: routingpolicy.PinNeverExpires,
	}, found: true}
	svc := withHMMPorts(NewService(fr, dispatch.NewClients(nil), nil, store, false,
		providers.ProviderAnthropic, "claude-haiku-4-5", nil)).
		WithDeploymentKeyedProviders(keyed(
			providers.ProviderAnthropic, providers.ProviderAnthropicGateway))

	env := forceCommandEnv(t)
	feats := env.RoutingFeatures()
	res, err := svc.runTurnLoop(
		excludedProvidersCtx(providers.ProviderAnthropic),
		env, feats, testTurnRequest(
			excludedProvidersCtx(providers.ProviderAnthropic), "key-1", uuid.New()),

		"", nil,
		router.Request{
			RequestedModel:   feats.Model,
			EnabledProviders: keyed(providers.ProviderAnthropicGateway),
		})

	require.NoError(t, err)
	assert.True(t, res.StickyHit, "the force must survive on the permitted binding")
	assert.Equal(t, providers.ProviderAnthropicGateway, res.Decision.Provider)
	assert.Equal(t, "claude-opus-5", res.Decision.Model)
	assert.Empty(t, fr.captured, "the pin must not fall through to the scorer")
}

// TestTurnLoop_StrikeExemptionCoversRemappedBinding: strike exemption must
// cover the remapped binding, or a 529 strike on it vetoes the force.
func TestTurnLoop_StrikeExemptionCoversRemappedBinding(t *testing.T) {
	fr := &tierProbeRouter{available: map[string]struct{}{"claude-haiku-4-5": {}}}
	store := &overwritingPinStore{pin: sessionpin.Pin{
		Provider:          providers.ProviderAnthropic,
		Model:             "claude-opus-5",
		Reason:            translate.ReasonUserForceModel,
		PinnedUntil:       routingpolicy.PinNeverExpires,
		DisabledProviders: []string{providers.ProviderAnthropicGateway},
	}, found: true}
	svc := withHMMPorts(NewService(fr, dispatch.NewClients(nil), nil, store, false,
		providers.ProviderAnthropic, "claude-haiku-4-5", nil)).
		WithDeploymentKeyedProviders(keyed(
			providers.ProviderAnthropic, providers.ProviderAnthropicGateway))

	env := forceCommandEnv(t)
	feats := env.RoutingFeatures()
	res, err := svc.runTurnLoop(
		excludedProvidersCtx(providers.ProviderAnthropic),
		env, feats, testTurnRequest(
			excludedProvidersCtx(providers.ProviderAnthropic), "key-1", uuid.New()),

		"", nil,
		router.Request{
			RequestedModel:   feats.Model,
			EnabledProviders: keyed(providers.ProviderAnthropicGateway),
		})

	require.NoError(t, err)
	assert.True(t, res.StickyHit, "a session strike must not veto an explicit force")
	assert.Equal(t, providers.ProviderAnthropicGateway, res.Decision.Provider)
}

// TestTurnLoop_HardPinnedTurnForcedPinFollowsSurvivingBinding: the hard-pin
// fast path needs the same remap or the force loses probe/compaction turns.
func TestTurnLoop_HardPinnedTurnForcedPinFollowsSurvivingBinding(t *testing.T) {
	fr := &tierProbeRouter{available: map[string]struct{}{"claude-haiku-4-5": {}}}
	store := &overwritingPinStore{pin: sessionpin.Pin{
		Provider:    providers.ProviderAnthropic,
		Model:       "claude-opus-5",
		Reason:      translate.ReasonUserForceModel,
		PinnedUntil: routingpolicy.PinNeverExpires,
	}, found: true}
	svc := withHMMPorts(NewService(fr, dispatch.NewClients(nil), nil, store, false,
		providers.ProviderAnthropic, "claude-haiku-4-5", nil)).
		WithDeploymentKeyedProviders(keyed(
			providers.ProviderAnthropic, providers.ProviderAnthropicGateway))

	env, err := translate.ParseAnthropic([]byte(
		`{"model":"claude-opus-4-8","max_tokens":1,"messages":[{"role":"user","content":"quota"}]}`))
	require.NoError(t, err)
	feats := env.RoutingFeatures()
	res, err := svc.runTurnLoop(
		excludedProvidersCtx(providers.ProviderAnthropic),
		env, feats, testTurnRequest(
			excludedProvidersCtx(providers.ProviderAnthropic), "key-1", uuid.New()),

		"", nil,
		router.Request{
			RequestedModel:   feats.Model,
			EnabledProviders: keyed(providers.ProviderAnthropicGateway),
		})

	require.NoError(t, err)
	require.Equal(t, turntype.Probe, res.TurnType, "fixture must exercise the hard-pinned path")
	assert.False(t, res.HardPinned, "the force outranks the hard pin")
	assert.Equal(t, "claude-opus-5", res.Decision.Model)
	assert.Equal(t, providers.ProviderAnthropicGateway, res.Decision.Provider)
}

func TestClassifyDispatchError_ForcedModelExcluded(t *testing.T) {
	cls, ok := ClassifyDispatchError(&ForcedModelExcludedError{
		Model:  "claude-opus-5",
		Reason: "claude-opus-5 is only served by anthropic, which is excluded on this installation",
	})

	require.True(t, ok)
	assert.Equal(t, http.StatusBadRequest, cls.Status)
	assert.True(t, cls.Kind.IsClientError(),
		"an excluded force is a client-input problem, not an upstream failure")
	assert.Contains(t, cls.Message, "claude-opus-5")
	// Sigil-free: this classifier has no request context to tell a Codex
	// caller (which needs "$") from a Claude Code one (which needs "/").
	assert.Contains(t, cls.Message, "unforce-model")
	assert.NotContains(t, cls.Message, "/unforce-model")
}

// Desugaring only covers routableUniverse; claude-opus-4-8 is passthrough-only
// and never in that set, so the allowlist check in forcedModelBinding must be direct.
func TestForcedModelBinding_RejectsPassthroughModelOutsideAllowlist(t *testing.T) {
	svc := withHMMPorts(NewService(nil, dispatch.NewClients(nil), nil, nil, false,
		providers.ProviderAnthropic, "claude-haiku-4-5", nil)).
		WithDeploymentKeyedProviders(keyed(providers.ProviderAnthropic)).
		// nil availableModels enumerates the full catalog and masks the passthrough-
		// only bypass; must be a routing-targets-only universe.
		WithAvailableModels(map[string]struct{}{"claude-opus-5": {}})

	ctx := context.WithValue(context.Background(),
		requestcontext.InstallationAllowedModelsContextKey{}, []string{"claude-opus-5"})

	binding, refusal := svc.forcedModelBinding(ctx, "claude-opus-4-8", providers.ProviderAnthropic)

	assert.Empty(t, binding, "a passthrough model outside the allowlist must not resolve a binding")
	assert.Contains(t, refusal.Error(), "allowed-model list",
		"the refusal must name the allowlist, not a generic exclusion")
}

// The allowlist must only ever narrow: an allowlisted model still forces fine.
func TestForcedModelBinding_AllowsPassthroughModelInsideAllowlist(t *testing.T) {
	svc := withHMMPorts(NewService(nil, dispatch.NewClients(nil), nil, nil, false,
		providers.ProviderAnthropic, "claude-haiku-4-5", nil)).
		WithDeploymentKeyedProviders(keyed(providers.ProviderAnthropic))

	ctx := context.WithValue(context.Background(),
		requestcontext.InstallationAllowedModelsContextKey{}, []string{"claude-opus-4-8"})

	binding, refusal := svc.forcedModelBinding(ctx, "claude-opus-4-8", providers.ProviderAnthropic)

	assert.Nil(t, refusal)
	assert.Equal(t, providers.ProviderAnthropic, binding)
}

// No allowlist configured = no restriction, so passthrough forcing is unchanged.
func TestForcedModelBinding_NoAllowlistLeavesPassthroughForcingUnchanged(t *testing.T) {
	svc := withHMMPorts(NewService(nil, dispatch.NewClients(nil), nil, nil, false,
		providers.ProviderAnthropic, "claude-haiku-4-5", nil)).
		WithDeploymentKeyedProviders(keyed(providers.ProviderAnthropic))

	binding, refusal := svc.forcedModelBinding(context.Background(), "claude-opus-4-8", providers.ProviderAnthropic)

	assert.Nil(t, refusal)
	assert.Equal(t, providers.ProviderAnthropic, binding)
}

func TestForcedModelBinding_RefreshesRetiredProviderOnSavedPin(t *testing.T) {
	svc := withHMMPorts(NewService(nil, dispatch.NewClients(nil), nil, nil, false,
		providers.ProviderAnthropic, "claude-haiku-4-5", nil)).
		WithDeploymentKeyedProviders(keyed(providers.ProviderOpenRouter))

	binding, refusal := svc.forcedModelBinding(
		context.Background(), "deepseek/deepseek-v4-flash", providers.ProviderMakora)

	assert.Nil(t, refusal)
	assert.Equal(t, providers.ProviderOpenRouter, binding,
		"a saved force pin must move off Makora after its V4 binding is retired")
}

func gatewayKeyCtx(model string) context.Context {
	return context.WithValue(context.Background(), credentials.ExternalAPIKeysContextKey{},
		[]*auth.ExternalAPIKey{{
			Provider:     providers.ProviderAnthropicGateway,
			Plaintext:    []byte("pat"),
			ModelAliases: map[string]string{model: "upstream-name"},
		}})
}

// Gateway-exclusive routing drops the vendor primary, so a force resolved to
// it would be rejected by the pin check and route automatically instead.
func TestForcedModelBinding_GatewayExclusivePinsTheGateway(t *testing.T) {
	svc := withHMMPorts(NewService(nil, dispatch.NewClients(nil), nil, nil, false,
		providers.ProviderAnthropic, "claude-haiku-4-5", nil)).
		WithDeploymentKeyedProviders(keyed(providers.ProviderAnthropic))

	binding, refusal := svc.forcedModelBinding(
		gatewayKeyCtx("claude-opus-5"), "claude-opus-5", providers.ProviderAnthropic)

	assert.Nil(t, refusal)
	assert.Equal(t, providers.ProviderAnthropicGateway, binding)
}

// A gateway serves only what its aliases name, so forcing anything else must
// be refused loudly rather than pinned to an unroutable vendor.
func TestForcedModelBinding_GatewayExclusiveRefusesUnaliasedModel(t *testing.T) {
	svc := withHMMPorts(NewService(nil, dispatch.NewClients(nil), nil, nil, false,
		providers.ProviderAnthropic, "claude-haiku-4-5", nil)).
		WithDeploymentKeyedProviders(keyed(providers.ProviderAnthropic))

	binding, refusal := svc.forcedModelBinding(
		gatewayKeyCtx("claude-opus-5"), "claude-haiku-4-5", providers.ProviderAnthropic)

	assert.Empty(t, binding)
	assert.Contains(t, refusal.Error(), "gateway keys")
}

// Gateway-exclusive forcing skips only the positive allowlist; an explicit
// exclusion still refuses the model.
func TestForcedModelBinding_GatewayExclusiveKeepsExplicitExclusion(t *testing.T) {
	svc := withHMMPorts(NewService(nil, dispatch.NewClients(nil), nil, nil, false,
		providers.ProviderAnthropic, "claude-haiku-4-5", nil))

	ctx := context.WithValue(gatewayKeyCtx("claude-opus-5"),
		requestcontext.InstallationAllowedModelsContextKey{}, []string{"claude-opus-5-5"})

	binding, refusal := svc.forcedModelBinding(ctx, "claude-opus-5", providers.ProviderAnthropic)
	assert.Nil(t, refusal, "the gateway, not the allowlist, bounds a force")
	assert.Equal(t, providers.ProviderAnthropicGateway, binding)

	ctx = context.WithValue(ctx, requestcontext.InstallationExcludedModelsContextKey{}, []string{"claude-opus-5"})
	binding, refusal = svc.forcedModelBinding(ctx, "claude-opus-5", providers.ProviderAnthropic)
	assert.Empty(t, binding)
	assert.Contains(t, refusal.Error(), "excluded on this installation")
}

func TestForceModelCommand_RejectsModelOutsideRequestSubset(t *testing.T) {
	store := &recordingPinStore{}
	svc := withHMMPorts(NewService(nil, dispatch.NewClients(nil), nil, store, false,
		providers.ProviderAnthropic, "claude-haiku-4-5", nil)).
		WithDeploymentKeyedProviders(keyed(providers.ProviderAnthropic))

	ctx := ctxWithRequestSubset(context.Background(), "claude-sonnet-5-5")
	env := forceCommandEnv(t)
	rec := httptest.NewRecorder()
	require.NoError(t, (forceModelCommands{s: svc}).handle(ctx, rec, env,
		translate.ForceModelResult{Model: "opus"}, routingpolicy.SessionTarget{Strategy: router.StrategyFromContext(ctx), InstallationID: uuid.New(), SessionKey: DeriveSessionKey(env, "key-1")},
		DeriveSessionKey(env, "key-1"), 10))

	assert.Empty(t, store.upserts, "a model outside x-weave-allowed-models must not be pinned")
	assert.Contains(t, rec.Body.String(), "force-model rejected")
	assert.Contains(t, rec.Body.String(), "x-weave-allowed-models")
}

func TestForceModelHeader_RefusesModelOutsideRequestSubset(t *testing.T) {
	store := &recordingPinStore{}
	svc := withHMMPorts(NewService(nil, dispatch.NewClients(nil), nil, store, false,
		providers.ProviderAnthropic, "claude-haiku-4-5", nil))

	env := forceCommandEnv(t)
	req, err := http.NewRequestWithContext(t.Context(), http.MethodPost, "/v1/messages", nil)
	require.NoError(t, err)
	req.Header.Set(requestcontext.ForceModelHeader, "opus")

	_, model, forceErr := svc.applyForceModelHeader(
		ctxWithRequestSubset(context.Background(), "claude-sonnet-5-5"), "", req,
		uuid.New(), DeriveSessionKey(env, "key-1"))

	require.ErrorIs(t, forceErr, ErrForcedModelExcluded)
	assert.Empty(t, model)
	assert.Empty(t, store.upserts, "a refused header force must not write a pin")
}

// TestForceModelCommand_RejectsModelWhoseProviderThisRequestCannotReach: a key
// whose requests reach only one provider must not accept a force of a model on
// another; the pin would be dropped on every following turn.
func TestForceModelCommand_RejectsModelWhoseProviderThisRequestCannotReach(t *testing.T) {
	store := &recordingPinStore{}
	svc := withHMMPorts(NewService(nil, dispatch.NewClients(nil), nil, store, false,
		providers.ProviderOpenAI, "gpt-5.4", nil)).
		WithDeploymentKeyedProviders(keyed(providers.ProviderOpenAI))

	env := forceCommandEnv(t)
	rec := httptest.NewRecorder()
	commands := forceModelCommands{s: svc, surface: providers.ProviderOpenAI, headers: http.Header{}}
	require.NoError(t, commands.handle(context.Background(), rec, env,
		translate.ForceModelResult{Model: "opus"}, routingpolicy.SessionTarget{Strategy: router.StrategyFromContext(context.Background()), InstallationID: uuid.New(), SessionKey: DeriveSessionKey(env, "key-1")},
		DeriveSessionKey(env, "key-1"), 10))

	assert.Empty(t, store.upserts, "an unreachable force must not write a pin")
	assert.Contains(t, rec.Body.String(), "force-model rejected")
	assert.Contains(t, rec.Body.String(), providers.ProviderAnthropic,
		"the caller must be told which provider is unreachable")
}

// TestForceModelCommand_ReachableProviderStillForces pins the boundary: the
// same force succeeds once the request can reach the model's provider.
func TestForceModelCommand_ReachableProviderStillForces(t *testing.T) {
	store := &recordingPinStore{}
	svc := withHMMPorts(NewService(nil, dispatch.NewClients(nil), nil, store, false,
		providers.ProviderOpenAI, "gpt-5.4", nil)).
		WithDeploymentKeyedProviders(keyed(providers.ProviderOpenAI, providers.ProviderAnthropic))

	env := forceCommandEnv(t)
	rec := httptest.NewRecorder()
	commands := forceModelCommands{s: svc, surface: providers.ProviderOpenAI, headers: http.Header{}}
	require.NoError(t, commands.handle(context.Background(), rec, env,
		translate.ForceModelResult{Model: "opus"}, routingpolicy.SessionTarget{Strategy: router.StrategyFromContext(context.Background()), InstallationID: uuid.New(), SessionKey: DeriveSessionKey(env, "key-1")},
		DeriveSessionKey(env, "key-1"), 10))

	require.Len(t, store.upserts, 1)
	assert.Equal(t, providers.ProviderAnthropic, store.upserts[0].Provider)
}

// TestForceModelBinding_FallsBackToAReachableBinding: a model with several
// bindings forces onto one the request can reach rather than being refused
// because its preferred binding is unreachable.
func TestForceModelBinding_FallsBackToAReachableBinding(t *testing.T) {
	svc := withHMMPorts(NewService(nil, dispatch.NewClients(nil), nil, &recordingPinStore{}, false,
		providers.ProviderOpenAI, "gpt-5.4", nil)).
		WithDeploymentKeyedProviders(keyed(providers.ProviderBedrock, providers.ProviderOpenRouter))
	resolver := forceModelResolver{s: svc}
	binding, ok := resolver.reachableBinding(context.Background(), multiBindingModel, providers.ProviderBedrock, keyed(providers.ProviderOpenRouter))
	require.True(t, ok)
	assert.Equal(t, providers.ProviderOpenRouter, binding)

	_, ok = resolver.reachableBinding(context.Background(), multiBindingModel, providers.ProviderBedrock, keyed(providers.ProviderOpenAI))
	assert.False(t, ok, "no binding of the model is reachable")
}

func TestForceModelHeader_RejectsModelWhoseProviderThisRequestCannotReach(t *testing.T) {
	store := &recordingPinStore{}
	svc := withHMMPorts(NewService(nil, dispatch.NewClients(nil), nil, store, false,
		providers.ProviderOpenAI, "gpt-5.4", nil)).
		WithDeploymentKeyedProviders(keyed(providers.ProviderOpenAI))

	env := forceCommandEnv(t)
	req, err := http.NewRequestWithContext(t.Context(), http.MethodPost, "/v1/chat/completions", nil)
	require.NoError(t, err)
	req.Header.Set(requestcontext.ForceModelHeader, "opus")

	_, model, forceErr := svc.applyForceModelHeader(context.Background(), providers.ProviderOpenAI, req,
		uuid.New(), DeriveSessionKey(env, "key-1"))

	require.ErrorIs(t, forceErr, ErrForcedModelExcluded)
	assert.Empty(t, model)
	assert.Empty(t, store.upserts, "an unreachable header force must not write a pin")
}

// TestForceModelServedBinding_UsesTheReachableBindingThisTurn: a force whose
// preferred binding is unreachable serves this turn on the reachable binding
// it was persisted with, instead of being dropped.
func TestForceModelServedBinding_UsesTheReachableBindingThisTurn(t *testing.T) {
	svc := withHMMPorts(NewService(nil, dispatch.NewClients(nil), nil, &recordingPinStore{}, false,
		providers.ProviderOpenAI, "gpt-5.4", nil)).
		WithDeploymentKeyedProviders(keyed(providers.ProviderBedrock, providers.ProviderOpenRouter))

	binding, refusal := forceModelResolver{s: svc}.servedBinding(context.Background(), multiBindingModel, providers.ProviderBedrock, keyed(providers.ProviderOpenRouter))

	require.Nil(t, refusal)
	assert.Equal(t, providers.ProviderOpenRouter, binding)

	// With no reachable binding the pinned one is returned so the turn loop's
	// pin judge drops the pin for this turn instead of refusing the request.
	binding, refusal = forceModelResolver{s: svc}.servedBinding(context.Background(), multiBindingModel, providers.ProviderBedrock, keyed(providers.ProviderOpenAI))

	require.Nil(t, refusal)
	assert.Equal(t, providers.ProviderBedrock, binding)
}

// TestRouteCommands_UnreachableHeaderWritesNoCommandPin: a route request that
// pairs a reachable /force-model command with an unreachable force header is
// refused without persisting the command's pin.
func TestRouteCommands_UnreachableHeaderWritesNoCommandPin(t *testing.T) {
	store := &recordingPinStore{}
	svc := withHMMPorts(NewService(nil, dispatch.NewClients(nil), nil, store, false,
		providers.ProviderOpenAI, "gpt-5.4", nil)).
		WithDeploymentKeyedProviders(keyed(providers.ProviderOpenAI))
	env, err := translate.ParseAnthropic([]byte(`{
		"model":"claude-opus-4-8",
		"messages":[{"role":"user","content":"/force-model gpt-5.4"}]
	}`))
	require.NoError(t, err)
	opus, _, known := resolveForceModel("opus")
	require.True(t, known)
	headers := http.Header{}
	headers.Set(requestcontext.ForceModelHeader, "opus")

	_, _, applyErr := routeChatCommands{s: svc, surface: providers.ProviderAnthropic}.apply(context.Background(), env, headers,
		router.StrategyFromContext(context.Background()), "key-1", uuid.New(), []string{"gpt-5.4", opus})

	require.ErrorIs(t, applyErr, ErrForcedModelExcluded)
	assert.Empty(t, store.upserts, "a refused route request must not persist the command's pin")
}

// TestForceModelBinding_FallsBackToAReachableGatewayAlias: with several gateway
// keys aliasing one model, a force lands on an alias this request can reach
// even when it is not the first alias.
func TestForceModelBinding_FallsBackToAReachableGatewayAlias(t *testing.T) {
	svc := withHMMPorts(NewService(nil, dispatch.NewClients(nil), nil, &recordingPinStore{}, false,
		providers.ProviderOpenAI, "gpt-5.4", nil))
	ctx := ctxWithExternalKeys(
		&auth.ExternalAPIKey{Provider: providers.ProviderAnthropicGateway, Plaintext: []byte("synthetic-a"), ModelAliases: map[string]string{multiBindingModel: "alias-a"}},
		&auth.ExternalAPIKey{Provider: providers.ProviderOpenAIGateway, Plaintext: []byte("synthetic-b"), ModelAliases: map[string]string{multiBindingModel: "alias-b"}},
	)
	resolver := forceModelResolver{s: svc}

	binding, ok := resolver.reachableBinding(ctx, multiBindingModel, providers.ProviderAnthropicGateway, keyed(providers.ProviderOpenAIGateway))

	require.True(t, ok)
	assert.Equal(t, providers.ProviderOpenAIGateway, binding)
}

// sessionRolePinStore serves its pin only under the ordinary session role, so
// the turn loop finds a user-forced session pin without a force-model pin.
type sessionRolePinStore struct{ overwritingPinStore }

func (s *sessionRolePinStore) Get(ctx context.Context, key [sessionpin.SessionKeyLen]byte, role string) (sessionpin.Pin, bool, error) {
	if strings.HasPrefix(role, routingpolicy.ForceModelSessionRole) {
		return sessionpin.Pin{}, false, nil
	}
	return s.overwritingPinStore.Get(ctx, key, role)
}

// TestTurnLoop_UserForcedSessionPinUsesTheReachableBinding: a user-forced
// session pin on a binding this request can't reach is served on the model's
// reachable binding, not dropped for the turn.
func TestTurnLoop_UserForcedSessionPinUsesTheReachableBinding(t *testing.T) {
	fr := &tierProbeRouter{available: map[string]struct{}{"claude-haiku-4-5": {}}}
	store := &sessionRolePinStore{overwritingPinStore{pin: sessionpin.Pin{
		Provider:    providers.ProviderBedrock,
		Model:       multiBindingModel,
		Reason:      translate.ReasonUserForceModel,
		PinnedUntil: routingpolicy.PinNeverExpires,
	}, found: true}}
	svc := withHMMPorts(NewService(fr, dispatch.NewClients(nil), nil, store, false,
		providers.ProviderAnthropic, "claude-haiku-4-5", nil)).
		WithDeploymentKeyedProviders(keyed(providers.ProviderBedrock, providers.ProviderOpenRouter))

	env := forceCommandEnv(t)
	feats := env.RoutingFeatures()
	res, err := svc.runTurnLoop(context.Background(), env, feats,
		testTurnRequest(context.Background(), "key-1", uuid.New()), "", nil,
		router.Request{RequestedModel: feats.Model, EnabledProviders: keyed(providers.ProviderOpenRouter)})

	require.NoError(t, err)
	assert.Equal(t, multiBindingModel, res.Decision.Model)
	assert.Equal(t, providers.ProviderOpenRouter, res.Decision.Provider)
}

// TestForceModelCommand_BYOKKeyMakesUndeployedBindingServable: a deployment
// without its own OpenRouter key still serves a forced model on that binding
// when the customer brings a working OpenRouter key.
func TestForceModelCommand_BYOKKeyMakesUndeployedBindingServable(t *testing.T) {
	store := &recordingPinStore{}
	svc := withHMMPorts(NewService(nil, dispatch.NewClients(nil), nil, store, false,
		providers.ProviderAnthropic, "claude-haiku-4-5", nil)).
		WithDeploymentKeyedProviders(keyed(providers.ProviderAnthropic))

	byok := &auth.ExternalAPIKey{ID: "ext-openrouter", Provider: providers.ProviderOpenRouter, Plaintext: []byte("sk-or-test")}
	ctx := context.WithValue(context.Background(), credentials.ExternalAPIKeysContextKey{}, []*auth.ExternalAPIKey{byok})

	env := forceCommandEnv(t)
	rec := httptest.NewRecorder()
	require.NoError(t, (forceModelCommands{s: svc}).handle(
		ctx, rec, env,
		translate.ForceModelResult{Model: router.ModelGemini4Neon}, routingpolicy.SessionTarget{Strategy: router.StrategyFromContext(ctx), InstallationID: uuid.New(), SessionKey: DeriveSessionKey(env, "key-1")},

		DeriveSessionKey(env, "key-1"), 10))

	require.Len(t, store.upserts, 1)
	assert.Equal(t, providers.ProviderOpenRouter, store.upserts[0].Provider,
		"the pin must land on the customer-keyed binding, not the undeployed Google primary")
}
