package proxy_test

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/google/uuid"
	"github.com/stretchr/testify/require"

	"weave-os/router/internal/auth"
	"weave-os/router/internal/credentials"
	"weave-os/router/internal/flags"
	"weave-os/router/internal/providers"
	"weave-os/router/internal/proxy"
	"weave-os/router/internal/requestcontext"
	"weave-os/router/internal/router"
)

const routeGeminiCodexBody = `{"contents":[{"role":"user","parts":[{"text":"hi"}]}]}`

func TestGeminiRouteSuppressesCodexFundingForAntigravityCrossFormat(t *testing.T) {
	headers := http.Header{}
	headers.Set("Authorization", "Bearer eyJhbGciOi.codex.jwt")
	headers.Set("ChatGPT-Account-ID", "acct-antigravity")
	ctx := requestcontext.WithClientIdentity(context.Background(), requestcontext.ClientIdentity{ClientApp: requestcontext.ClientAppAntigravity})
	ctx = credentials.WithManagedSubscriptionCandidates(ctx, []*auth.SubscriptionAccount{{
		ID: "synthetic-codex-seat", Provider: auth.SubscriptionProviderCodex,
		Enabled: true, State: auth.SubscriptionAccountStateUnknown,
	}})
	ctx = context.WithValue(ctx, credentials.ExternalAPIKeysContextKey{}, []*auth.ExternalAPIKey{{InstallationID: uuid.NewString(), Provider: providers.ProviderGoogle, Plaintext: []byte("synthetic-google-key")}})

	served := &fakeRouter{decision: googleRouteDecision()}
	svc := routeServingParitySvc(served)
	servedReq := httptest.NewRequestWithContext(ctx, http.MethodPost, "/v1beta/models/auto:generateContent", nil)
	servingErr := svc.ProxyGeminiGenerateContent(ctx, []byte(routeGeminiCodexBody), httptest.NewRecorder(), servedReq)
	require.NoError(t, servingErr)
	require.NotNil(t, served.capturedReq)

	routed := &fakeRouter{decision: googleRouteDecision()}
	routeCtx := flags.WithOverrides(ctx, flags.Overrides{Strings: map[flags.Key]string{flags.KeyRouteDecisionFormat: string(flags.RouteDecisionFormatCompact)}})
	_, routedErr := proxy.NewGeminiRouteDecider(routeServingParitySvc(routed)).RouteGeminiRequest(routeCtx, router.EndpointGeminiGenerate, []byte(routeGeminiCodexBody), headers)
	require.NoError(t, routedErr)
	require.NotNil(t, routed.capturedReq)

	require.Equal(t, served.capturedReq.PlanProviders, routed.capturedReq.PlanProviders)
	require.NotContains(t, routed.capturedReq.PlanProviders, providers.ProviderOpenAI)
}
