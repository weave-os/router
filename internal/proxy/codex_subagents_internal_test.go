package proxy

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/google/uuid"
	"github.com/stretchr/testify/require"

	"weave-os/router/internal/auth"
	"weave-os/router/internal/requestcontext"
	"weave-os/router/internal/router/sessionpin"
	"weave-os/router/internal/routingpolicy"
	"weave-os/router/internal/translate"
)

func TestCodexPickerRespectsPolicyChange(t *testing.T) {
	h := standInHMMHarness()
	h.svc.pinStore = newForceModelMapStore()
	identity := requestcontext.ClientIdentity{ClientApp: requestcontext.ClientAppCodex, SessionID: "parent"}
	ctx := context.WithValue(auth.WithClientModelPassthrough(h.ctx), ClientIdentityContextKey{}, identity)
	key := deriveForceModelSessionKeyForRequest(ctx, nil, requestcontext.APIKeyIDFromContext(ctx), [sessionpin.SessionKeyLen]byte{})
	pins := routingpolicy.NewForceModelPins(h.svc.pinStore, h.svc.clock.Now)
	require.NoError(t, pins.EnableWeaveSubagents(ctx, uuid.New(), key))
	req := httptest.NewRequestWithContext(ctx, http.MethodPost, "/v1/responses", nil)
	req.Header.Set("X-OpenAI-Subagent", "collab_spawn")
	routed, _ := codexPickerContext(ctx, h.svc, req, nil, translate.ResponsesConversion{})
	require.False(t, auth.ClientModelPassthroughFrom(routed))

	for _, restricted := range []context.Context{
		auth.WithRoutingPolicy(ctx, auth.RoutingPolicy{Mode: auth.RoutingPolicyAssigned, Revision: 1}),
		auth.WithRoutingPolicy(ctx, auth.RoutingPolicy{Mode: auth.RoutingPolicyPassthrough, Revision: 1}),
		context.WithValue(ctx, auth.BlindExperimentContextKey{}, auth.BlindExperimentState{Active: true, Arm: auth.BlindExperimentArmPassthrough}),
	} {
		picked, child := codexPickerContext(restricted, h.svc, req.WithContext(restricted), nil, translate.ResponsesConversion{})
		require.True(t, auth.ClientModelPassthroughFrom(picked))
		require.Empty(t, child.Header.Get("X-Weave-Subagent-Type"))
	}
}
