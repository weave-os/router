package proxy

import (
	"context"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"weave-os/router/internal/auth"
	"weave-os/router/internal/credentials"
	"weave-os/router/internal/providers"
	"weave-os/router/internal/requestcontext"
	"weave-os/router/internal/router"

	"github.com/google/uuid"
)

// gatewayOrgCtx is a request from an organization whose own gateway serves
// the harness's primary model.
func gatewayOrgCtx() context.Context {
	return context.WithValue(orgCtx(uuid.NewString()), credentials.ExternalAPIKeysContextKey{}, []*auth.ExternalAPIKey{
		{Provider: providers.ProviderAnthropicGateway, Plaintext: []byte("synthetic-key"), ModelAliases: map[string]string{rescuedPrimaryModel: rescuedPrimaryModel}},
	})
}

// routed returns the context a turn routes and dispatches under, and the
// function that ends the turn: routing claims the overload probe due for the
// request, if there is one, and the turn holds it until it ends.
func (h *overloadHarness) routed(ctx context.Context) (context.Context, func()) {
	keys := credentials.ExternalKeysFromContext(ctx)
	req := router.Request{GatewayProviders: credentials.GatewayProviders(keys), CustomBindings: credentials.CustomBindings(keys)}
	probe, release, claimed := h.svc.claimOverloadProbe(ctx, req)
	if !claimed {
		return ctx, func() {}
	}
	return withOverloadProbe(ctx, probe), release
}

// gatewayTurn is the breaker's view of one turn served through the
// organization's own gateway: routing claims a due probe, dispatch reports the
// gateway's answer for the primary model, and the turn ends.
func (h *overloadHarness) gatewayTurn(ctx context.Context, answer error) {
	ctx, end := h.routed(ctx)
	defer end()
	h.svc.throttling.Overload.RecordOutcome(ctx, overloadOrg(ctx), rescuedPrimaryModel, providers.ProviderAnthropicGateway, false, answer)
}

// A turn served through an organization's own gateway is no evidence about
// the provider: the shared circuit stays open for the organizations that
// confirmed it, and its probe is still there for a provider-direct turn.
func TestOverloadBreaker_GatewaySuccessLeavesSharedCircuitOpen(t *testing.T) {
	h := newOverloadHarness(true)
	h.turn(t, h.ctx())
	h.turn(t, h.ctx())
	require.True(t, h.withdrawn())
	h.clock = h.clock.Add(30 * time.Second)

	h.gatewayTurn(gatewayOrgCtx(), nil)

	assert.True(t, h.withdrawn(), "a gateway success does not close the shared circuit")
	h.primary.failWith = nil
	assert.Equal(t, rescuedPrimaryModel, h.turn(t, h.ctx()).Header().Get(requestcontext.HeaderRouterModel), "a provider-direct turn still probes the model")
	assert.False(t, h.withdrawn(), "the provider-direct probe closes the circuit")
}

// A 529 from an organization's own gateway counts against that organization's
// circuit only: the shared circuit keeps its recovery time, so the
// provider-direct probe due after the first 30s still runs.
func TestOverloadBreaker_GatewayOverloadLeavesSharedCircuitDue(t *testing.T) {
	h := newOverloadHarness(true)
	gateway := gatewayOrgCtx()
	h.turn(t, h.ctx())
	h.turn(t, h.ctx())
	require.True(t, h.withdrawn())
	h.clock = h.clock.Add(30 * time.Second)

	h.gatewayTurn(gateway, overloaded529())
	h.gatewayTurn(gateway, overloaded529())

	assert.Contains(t, h.registry.Withdrawn(overloadOrg(gateway)), rescuedPrimaryModel, "both overloads count against the gateway organization's own circuit")
	h.primary.failWith = nil
	assert.Equal(t, rescuedPrimaryModel, h.turn(t, h.ctx()).Header().Get(requestcontext.HeaderRouterModel), "the shared circuit is still due after its first 30s")
	assert.False(t, h.withdrawn())
}

// A gateway organization waits out its own circuit: the shared circuit coming
// due does not put the model back into its automatic selection, and its own
// probe, once due, resolves its own circuit only.
func TestOverloadBreaker_GatewayOrganizationWaitsOutItsOwnCircuit(t *testing.T) {
	h := newOverloadHarness(true)
	gateway := gatewayOrgCtx()
	h.strike(h.org, 2)
	h.clock = h.clock.Add(10 * time.Second)
	h.gatewayTurn(gateway, overloaded529())
	h.gatewayTurn(gateway, overloaded529())
	require.Contains(t, h.registry.Withdrawn(overloadOrg(gateway)), rescuedPrimaryModel)
	h.clock = h.clock.Add(20 * time.Second)

	routed, end := h.routed(gateway)
	assert.Contains(t, h.svc.globalAutomaticExcludedModels(routed), rescuedPrimaryModel, "the shared circuit is due, the gateway organization's own is not")
	end()

	h.clock = h.clock.Add(10 * time.Second)
	h.gatewayTurn(gateway, nil)
	assert.NotContains(t, h.registry.Withdrawn(overloadOrg(gateway)), rescuedPrimaryModel, "its own probe closed its own circuit")
	assert.True(t, h.withdrawn(), "the shared circuit is still open")
}
