package proxy_test

import (
	"context"
	"net/http"
	"testing"
	"time"

	"weave-os/router/internal/auth"
	"weave-os/router/internal/dispatch"
	"weave-os/router/internal/flags"
	"weave-os/router/internal/providers"
	"weave-os/router/internal/proxy"
	"weave-os/router/internal/requestcontext"
	"weave-os/router/internal/router"
	"weave-os/router/internal/router/hmm"
	"weave-os/router/internal/router/sessionpin"
	"weave-os/router/internal/subscriptions/entitlement"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

const routeDecisionEffortBody = `{"model":"weave-auto","output_config":{"effort":"xhigh"},"messages":[{"role":"user","content":"original prompt"}]}`

func routeDecisionCtx(format flags.RouteDecisionFormat) (context.Context, http.Header) {
	headers := http.Header{}
	headers.Set(requestcontext.ClaudeCodeSessionHeader, "route-decision-session")
	overrides := flags.Overrides{Strings: map[flags.Key]string{flags.KeyRouteDecisionFormat: string(format)}}
	return flags.WithOverrides(authedCtx(uuid.New().String()), overrides), headers
}

func TestRouteAnthropicRequest_CompactWritesTheDecisionAsTheSessionPin(t *testing.T) {
	store := newFakePinStore()
	svc := newPinSvc(&fakeRouter{decision: router.Decision{Provider: "anthropic", Model: "claude-sonnet-5-5", Reason: "cluster:v0.2"}}, store)
	ctx, headers := routeDecisionCtx(flags.RouteDecisionFormatCompact)

	decision, err := svc.RouteAnthropicRequest(ctx, []byte(pinTestBody), headers)

	require.NoError(t, err)
	assert.Equal(t, "claude-sonnet-5-5", decision.Model)
	waitForUpsert(t, store)
	store.mu.Lock()
	defer store.mu.Unlock()
	require.NotEmpty(t, store.upserts)
	assert.Equal(t, "claude-sonnet-5-5", store.upserts[len(store.upserts)-1].Model)
}

func TestRouteAnthropicRequest_CompactKeepsTheSessionOnItsPin(t *testing.T) {
	store := newFakePinStore()
	store.persistUpserts = true
	fr := &fakeRouter{decision: router.Decision{Provider: "anthropic", Model: "claude-sonnet-5-5", Reason: "cluster:v0.2"}}
	svc := newPinSvc(fr, store)
	ctx, headers := routeDecisionCtx(flags.RouteDecisionFormatCompact)

	_, err := svc.RouteAnthropicRequest(ctx, []byte(pinTestBody), headers)
	require.NoError(t, err)
	waitForUpsert(t, store)
	fr.decision = router.Decision{Provider: "anthropic", Model: "claude-opus-5-5", Reason: "cluster:v0.2"}

	decision, err := svc.RouteAnthropicRequest(ctx, []byte(pinTestBody), headers)

	require.NoError(t, err)
	assert.Equal(t, "claude-sonnet-5-5", decision.Model)
}

func TestRouteAnthropicRequest_FullKeepsItsEffortAndWritesNoSessionPin(t *testing.T) {
	store := newFakePinStore()
	svc := newPinSvc(&fakeRouter{decision: router.Decision{Provider: "anthropic", Model: "claude-sonnet-5-5", Reason: "cluster:v0.2"}}, store)
	ctx, headers := routeDecisionCtx(flags.RouteDecisionFormatFull)

	decision, err := svc.RouteAnthropicRequest(ctx, []byte(routeDecisionEffortBody), headers)

	require.NoError(t, err)
	assert.Empty(t, decision.Effort)
	store.mu.Lock()
	defer store.mu.Unlock()
	assert.Empty(t, store.upserts)
}

func TestRouteAnthropicRequest_CompactReturnsTheRequestedEffort(t *testing.T) {
	for _, model := range []string{"claude-opus-5-5", "claude-sonnet-5-5", "claude-haiku-5-5"} {
		svc := newPinSvc(&fakeRouter{decision: router.Decision{Provider: "anthropic", Model: model, Reason: "cluster:v0.2"}}, newFakePinStore())
		ctx, headers := routeDecisionCtx(flags.RouteDecisionFormatCompact)

		decision, err := svc.RouteAnthropicRequest(ctx, []byte(routeDecisionEffortBody), headers)

		require.NoError(t, err)
		assert.Equal(t, "xhigh", decision.Effort, model)
	}
}

func TestRouteAnthropicRequest_CompactKeepsTheRoutersOwnEffort(t *testing.T) {
	svc := newPinSvc(&fakeRouter{decision: router.Decision{Provider: "anthropic", Model: "claude-opus-5-5", Effort: "low", Reason: "cluster:v0.2"}}, newFakePinStore())
	ctx, headers := routeDecisionCtx(flags.RouteDecisionFormatCompact)

	decision, err := svc.RouteAnthropicRequest(ctx, []byte(routeDecisionEffortBody), headers)

	require.NoError(t, err)
	assert.Equal(t, "low", decision.Effort)
}

func TestRouteAnthropicRequest_CompactRoutesOnlyAmongTheContractModels(t *testing.T) {
	store := newFakePinStore()
	store.hasPin = true
	store.pin = sessionpin.Pin{Provider: "openai", Model: "gpt-5", Reason: "cluster:v0.2", PinnedUntil: time.Now().Add(30 * time.Minute), FirstPinnedAt: time.Now().Add(-time.Minute)}
	fr := &fakeRouter{decision: router.Decision{Provider: "anthropic", Model: "claude-sonnet-5-5", Reason: "cluster:v0.2"}}
	svc := newPinSvc(fr, store)
	ctx, headers := routeDecisionCtx(flags.RouteDecisionFormatCompact)

	decision, err := svc.RouteAnthropicRequest(ctx, []byte(pinTestBody), headers)

	require.NoError(t, err)
	assert.Equal(t, "claude-sonnet-5-5", decision.Model)
	require.NotNil(t, fr.capturedReq)
	assert.Equal(t, map[string]struct{}{"claude-opus-5-5": {}, "claude-sonnet-5-5": {}, "claude-haiku-5-5": {}}, fr.capturedReq.Candidates.AllowedModels)
}

func TestRouteAnthropicRequest_CompactRoutesAmongTheOrganizationsConfiguredModels(t *testing.T) {
	fr := &fakeRouter{decision: router.Decision{Provider: "openai", Model: "gpt-5", Reason: "cluster:v0.2"}}
	svc := newPinSvc(fr, newFakePinStore())
	headers := http.Header{}
	headers.Set(requestcontext.ClaudeCodeSessionHeader, "route-decision-session")
	overrides := flags.Overrides{Strings: map[flags.Key]string{
		flags.KeyRouteDecisionFormat: string(flags.RouteDecisionFormatCompact),
		flags.KeyRouteDecisionModels: "gpt-5,claude-opus-5-5",
	}}
	ctx := flags.WithOverrides(authedCtx(uuid.New().String()), overrides)

	decision, err := svc.RouteAnthropicRequest(ctx, []byte(pinTestBody), headers)

	require.NoError(t, err)
	assert.Equal(t, "gpt-5", decision.Model)
	require.NotNil(t, fr.capturedReq)
	assert.Equal(t, map[string]struct{}{"gpt-5": {}, "claude-opus-5-5": {}}, fr.capturedReq.Candidates.AllowedModels)
}

func TestRouteAnthropicRequest_CompactRefusesWhenNoContractModelIsAllowed(t *testing.T) {
	fr := &fakeRouter{decision: router.Decision{Provider: "openai", Model: "gpt-5", Reason: "cluster:v0.2"}}
	svc := newPinSvc(fr, newFakePinStore())
	ctx, headers := routeDecisionCtx(flags.RouteDecisionFormatCompact)
	ctx = context.WithValue(ctx, requestcontext.InstallationAllowedModelsContextKey{}, []string{"gpt-5"})

	_, err := svc.RouteAnthropicRequest(ctx, []byte(pinTestBody), headers)

	require.Error(t, err)
	assert.Zero(t, fr.routeCalls)
}

func TestRouteAnthropicRequest_CompactKeepsTheRequestedEffortWithThinkingOff(t *testing.T) {
	svc := newPinSvc(&fakeRouter{decision: router.Decision{Provider: "anthropic", Model: "claude-opus-5-5", Reason: "cluster:v0.2"}}, newFakePinStore())
	ctx, headers := routeDecisionCtx(flags.RouteDecisionFormatCompact)
	body := `{"model":"weave-auto","thinking":{"type":"disabled"},"output_config":{"effort":"xhigh"},"messages":[{"role":"user","content":"original prompt"}]}`

	decision, err := svc.RouteAnthropicRequest(ctx, []byte(body), headers)

	require.NoError(t, err)
	assert.Equal(t, "xhigh", decision.Effort)
}

func TestRouteAnthropicRequest_CompactKeysOpenCodeSessionsOnTheirNativeHeader(t *testing.T) {
	store := newFakePinStore()
	store.persistUpserts = true
	fr := &fakeRouter{decision: router.Decision{Provider: "anthropic", Model: "claude-sonnet-5-5", Reason: "cluster:v0.2"}}
	svc := newPinSvc(fr, store)
	overrides := flags.Overrides{Strings: map[flags.Key]string{flags.KeyRouteDecisionFormat: string(flags.RouteDecisionFormatCompact)}}
	ctx := flags.WithOverrides(authedCtx(uuid.New().String()), overrides)
	openCodeHeaders := func(session string) http.Header {
		headers := http.Header{}
		headers.Set("User-Agent", "opencode/1.0.0")
		headers.Set(requestcontext.OpenCodeSessionHeader, session)
		return headers
	}

	_, err := svc.RouteAnthropicRequest(ctx, []byte(pinTestBody), openCodeHeaders("opencode-session-a"))
	require.NoError(t, err)
	waitForUpsert(t, store)
	firstKey := store.upserts[len(store.upserts)-1].SessionKey
	fr.decision = router.Decision{Provider: "anthropic", Model: "claude-opus-5-5", Reason: "cluster:v0.2"}

	_, err = svc.RouteAnthropicRequest(ctx, []byte(pinTestBody), openCodeHeaders("opencode-session-b"))
	require.NoError(t, err)
	waitForUpsert(t, store)

	store.mu.Lock()
	defer store.mu.Unlock()
	assert.NotEqual(t, firstKey, store.upserts[len(store.upserts)-1].SessionKey)
}

func TestRouteAnthropicRequest_CompactLimitsTheScorerOnADedicatedServingPlan(t *testing.T) {
	fr := &fakeRouter{decision: router.Decision{Provider: "anthropic", Model: "claude-sonnet-5-5", Reason: "cluster:v0.2"}}
	svc := newPinSvc(fr, newFakePinStore())
	ctx, headers := routeDecisionCtx(flags.RouteDecisionFormatCompact)
	ctx = requestcontext.WithServingIdentity(ctx, requestcontext.ServingIdentity{Plan: string(entitlement.PlanMax), StateNamespace: "synthetic-binding", ReleaseID: "synthetic-release", BindingID: "synthetic-binding"})

	_, err := svc.RouteAnthropicRequest(ctx, []byte(pinTestBody), headers)

	require.NoError(t, err)
	require.NotNil(t, fr.capturedReq)
	assert.Equal(t, map[string]struct{}{"claude-opus-5-5": {}, "claude-sonnet-5-5": {}, "claude-haiku-5-5": {}}, fr.capturedReq.Candidates.AllowedModels)
}

func signedHistoryRouteDecisionSvc(fr *fakeRouter) *proxy.Service {
	return proxy.WithStrategyPorts(proxy.NewService(fr, dispatch.NewClients(map[string]providers.Client{providers.ProviderAnthropic: &fakeProvider{}, providers.ProviderGoogle: &fakeProvider{}}), nil, newFakePinStore(), false, providers.ProviderAnthropic, "claude-haiku-4-5", nil), hmm.ServingPorts())
}

func toolHistoryBody(toolUseSignature string) string {
	return `{"model":"gemini-4-carbon","max_tokens":64,"messages":[{"role":"user","content":"look it up"},{"role":"assistant","content":[{"type":"tool_use","id":"toolu_1","name":"lookup","input":{}` + toolUseSignature + `}]},{"role":"user","content":[{"type":"tool_result","tool_use_id":"toolu_1","content":"ok"}]}]}`
}

func TestRouteAnthropicRequest_ClientSelectedSignedHistoryModelOutsideRosterRoutesUnsignedToolHistory(t *testing.T) {
	fr := &fakeRouter{decision: router.Decision{Provider: "anthropic", Model: "claude-sonnet-5-5", Reason: "cluster:v0.2"}}
	ctx, headers := routeDecisionCtx(flags.RouteDecisionFormatFull)

	_, err := signedHistoryRouteDecisionSvc(fr).RouteAnthropicRequest(auth.WithClientModelPassthrough(ctx), []byte(toolHistoryBody("")), headers)

	require.NoError(t, err)
	require.NotNil(t, fr.capturedReq, "route decision must fall back to routing instead of passing the client model through")
	assert.Contains(t, fr.capturedReq.Candidates.ExcludedModels, "gemini-4-carbon")
}

func TestRouteAnthropicRequest_ClientSelectedSignedHistoryModelPassesThroughSignedToolHistory(t *testing.T) {
	fr := &fakeRouter{decision: router.Decision{Provider: "anthropic", Model: "claude-sonnet-5-5", Reason: "cluster:v0.2"}}
	ctx, headers := routeDecisionCtx(flags.RouteDecisionFormatFull)

	decision, err := signedHistoryRouteDecisionSvc(fr).RouteAnthropicRequest(auth.WithClientModelPassthrough(ctx), []byte(toolHistoryBody(`,"thought_signature":"c2ln"`)), headers)

	require.NoError(t, err)
	assert.Equal(t, "gemini-4-carbon", decision.Model)
	assert.Zero(t, fr.routeCalls)
}
