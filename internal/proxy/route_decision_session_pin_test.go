package proxy_test

import (
	"context"
	"net/http"
	"testing"

	"weave-os/router/internal/flags"
	"weave-os/router/internal/requestcontext"
	"weave-os/router/internal/router"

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
