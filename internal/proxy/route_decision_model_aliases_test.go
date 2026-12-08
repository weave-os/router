package proxy_test

import (
	"context"
	"net/http"
	"testing"

	"weave-os/router/internal/flags"
	"weave-os/router/internal/requestcontext"
	"weave-os/router/internal/router"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func aliasedRouteDecisionCtx(aliases map[string]string) (context.Context, http.Header) {
	ctx, headers := routeDecisionCtx(flags.RouteDecisionFormatCompact)
	return requestcontext.WithRouteDecisionModelAliases(ctx, aliases), headers
}

func TestRouteAnthropicRequest_CompactRoutesAmongTheInstallationsModelAliases(t *testing.T) {
	fr := &fakeRouter{decision: router.Decision{Provider: "openai", Model: "gpt-6-luna", Reason: "cluster:v0.2"}}
	svc := newPinSvc(fr, newFakePinStore())
	ctx, headers := aliasedRouteDecisionCtx(map[string]string{"gpt-6-luna": "openai-gpt-6-luna", "claude-opus-5-5": "claude-opus-5-5"})

	decision, err := svc.RouteAnthropicRequest(ctx, []byte(pinTestBody), headers)

	require.NoError(t, err)
	assert.Equal(t, "gpt-6-luna", decision.Model, "routing keeps the catalog id")
	require.NotNil(t, fr.capturedReq)
	assert.Equal(t, map[string]struct{}{"gpt-6-luna": {}, "claude-opus-5-5": {}}, fr.capturedReq.Candidates.AllowedModels)
}

func TestRouteAnthropicRequest_CompactIntersectsModelAliasesWithTheInstallationsAllowedModels(t *testing.T) {
	fr := &fakeRouter{decision: router.Decision{Provider: "anthropic", Model: "claude-opus-5-5", Reason: "cluster:v0.2"}}
	svc := newPinSvc(fr, newFakePinStore())
	ctx, headers := aliasedRouteDecisionCtx(map[string]string{"gpt-6-luna": "openai-gpt-6-luna", "claude-opus-5-5": "gateway-opus"})
	ctx = context.WithValue(ctx, requestcontext.InstallationAllowedModelsContextKey{}, []string{"claude-opus-5-5", "claude-sonnet-5-5"})

	_, err := svc.RouteAnthropicRequest(ctx, []byte(pinTestBody), headers)

	require.NoError(t, err)
	require.NotNil(t, fr.capturedReq)
	assert.Equal(t, map[string]struct{}{"claude-opus-5-5": {}}, fr.capturedReq.Candidates.AllowedModels)
}

func TestRouteAnthropicRequest_CompactRefusesWhenNoAliasedModelIsAllowed(t *testing.T) {
	fr := &fakeRouter{decision: router.Decision{Provider: "anthropic", Model: "claude-opus-5-5", Reason: "cluster:v0.2"}}
	svc := newPinSvc(fr, newFakePinStore())
	ctx, headers := aliasedRouteDecisionCtx(map[string]string{"gpt-6-luna": "openai-gpt-6-luna"})
	ctx = context.WithValue(ctx, requestcontext.InstallationAllowedModelsContextKey{}, []string{"claude-opus-5-5"})

	_, err := svc.RouteAnthropicRequest(ctx, []byte(pinTestBody), headers)

	require.Error(t, err)
	assert.Zero(t, fr.routeCalls)
}

func TestRouteAnthropicRequest_CompactKeepsAnAliasedSessionOnItsCatalogPin(t *testing.T) {
	store := newFakePinStore()
	store.persistUpserts = true
	fr := &fakeRouter{decision: router.Decision{Provider: "anthropic", Model: "claude-sonnet-5-5", Reason: "cluster:v0.2"}}
	svc := newPinSvc(fr, store)
	ctx, headers := aliasedRouteDecisionCtx(map[string]string{"claude-sonnet-5-5": "gateway-sonnet", "claude-opus-5-5": "gateway-opus"})

	_, err := svc.RouteAnthropicRequest(ctx, []byte(pinTestBody), headers)
	require.NoError(t, err)
	waitForUpsert(t, store)
	store.mu.Lock()
	assert.Equal(t, "claude-sonnet-5-5", store.upserts[len(store.upserts)-1].Model, "the pin stores the catalog id, never the alias")
	store.mu.Unlock()
	fr.decision = router.Decision{Provider: "anthropic", Model: "claude-opus-5-5", Reason: "cluster:v0.2"}

	decision, err := svc.RouteAnthropicRequest(ctx, []byte(pinTestBody), headers)

	require.NoError(t, err)
	assert.Equal(t, "claude-sonnet-5-5", decision.Model)
}
