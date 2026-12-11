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

// gatewayOrgCtx is a request from org sent through the organization's own
// gateway, which serves the harness's primary model.
func gatewayOrgCtx(org string) context.Context {
	return context.WithValue(orgCtx(org), credentials.ExternalAPIKeysContextKey{}, []*auth.ExternalAPIKey{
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

// primaryWithdrawn reports whether the primary model is out of automatic
// selection for a request routed under ctx.
func (h *overloadHarness) primaryWithdrawn(ctx context.Context) bool {
	_, withdrawn := h.svc.globalAutomaticExcludedModels(ctx)[rescuedPrimaryModel]
	return withdrawn
}

// gatewayTurn is the breaker's view of one turn sent through the
// organization's own gateway: routing claims a due probe and picks the
// primary model unless it is withdrawn, dispatch reports the gateway's answer,
// and the turn ends.
func (h *overloadHarness) gatewayTurn(ctx context.Context, answer error) {
	ctx, end := h.routed(ctx)
	defer end()
	if h.primaryWithdrawn(ctx) {
		return
	}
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

	h.gatewayTurn(gatewayOrgCtx(uuid.NewString()), nil)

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
	gateway := gatewayOrgCtx(uuid.NewString())
	h.turn(t, h.ctx())
	h.turn(t, h.ctx())
	require.True(t, h.withdrawn())
	h.clock = h.clock.Add(30 * time.Second)

	h.gatewayTurn(gateway, overloaded529())
	h.gatewayTurn(gateway, overloaded529())

	assert.True(t, h.primaryWithdrawn(gateway), "both overloads count against the gateway organization's own circuit")
	h.primary.failWith = nil
	assert.Equal(t, rescuedPrimaryModel, h.turn(t, h.ctx()).Header().Get(requestcontext.HeaderRouterModel), "the shared circuit is still due after its first 30s")
	assert.False(t, h.withdrawn())
}

// A gateway organization waits out its own circuit: the shared circuit coming
// due does not put the model back into its automatic selection, and its own
// probe, once due, resolves its own circuit only.
func TestOverloadBreaker_GatewayOrganizationWaitsOutItsOwnCircuit(t *testing.T) {
	h := newOverloadHarness(true)
	gateway := gatewayOrgCtx(uuid.NewString())
	h.strike(h.org, 2)
	h.clock = h.clock.Add(10 * time.Second)
	h.gatewayTurn(gateway, overloaded529())
	h.gatewayTurn(gateway, overloaded529())
	require.True(t, h.primaryWithdrawn(gateway))
	h.clock = h.clock.Add(20 * time.Second)

	routed, end := h.routed(gateway)
	assert.True(t, h.primaryWithdrawn(routed), "the shared circuit is due, the gateway organization's own is not")
	end()

	h.clock = h.clock.Add(10 * time.Second)
	h.gatewayTurn(gateway, nil)
	assert.False(t, h.primaryWithdrawn(gateway), "its own probe closed its own circuit")
	assert.True(t, h.withdrawn(), "the shared circuit is still open")
}

// An organization with both circuits open for a model recovers each through
// its own traffic: the gateway probe is dispatched and closes the gateway
// circuit while the shared one stays open, the shared circuit no longer holds
// the organization's gateway requests back, and a provider-direct turn closes
// the shared circuit.
func TestOverloadBreaker_GatewayAndSharedCircuitsRecoverIndependently(t *testing.T) {
	h := newOverloadHarness(true)
	gateway := gatewayOrgCtx(h.org)
	h.turn(t, h.ctx())
	h.turn(t, h.ctx())
	require.True(t, h.withdrawn())
	for range 2 {
		h.registry.RecordOverload(h.org, rescuedPrimaryModel, true)
	}
	require.True(t, h.primaryWithdrawn(gateway))
	h.clock = h.clock.Add(30 * time.Second)

	routed, end := h.routed(gateway)
	assert.False(t, h.primaryWithdrawn(routed), "the gateway probe readmits the model for its own request")
	end()
	h.gatewayTurn(gateway, nil)

	assert.False(t, h.primaryWithdrawn(gateway), "the open shared circuit does not withdraw gateway traffic")
	assert.True(t, h.withdrawn(), "a gateway success does not close the shared circuit")
	h.primary.failWith = nil
	assert.Equal(t, rescuedPrimaryModel, h.turn(t, h.ctx()).Header().Get(requestcontext.HeaderRouterModel), "the provider-direct probe is dispatched")
	assert.False(t, h.withdrawn())
}
