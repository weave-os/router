package proxy

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"weave-os/router/internal/auth"
	"weave-os/router/internal/credentials"
	"weave-os/router/internal/dispatch"
	"weave-os/router/internal/policyregistry"
	"weave-os/router/internal/providers"
	"weave-os/router/internal/providers/openai"
	"weave-os/router/internal/requestcontext"
	"weave-os/router/internal/router"
	"weave-os/router/internal/subscriptions"
	"weave-os/router/internal/subscriptions/entitlement"
)

const syntheticCatalogTurn = `{"model":"auto","stream":true,"input":[{"type":"message","role":"user","content":[{"type":"input_text","text":"synthetic"}]}]}`

func serveSyntheticCodexCatalog(catalogETag, turnHint string) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		switch {
		case serveSyntheticCodexQuota(w, r):
		case r.URL.Path == "/models":
			if catalogETag != "" {
				w.Header().Set("ETag", catalogETag)
			}
			_, _ = io.WriteString(w, `{"models":[{"slug":"gpt-6-sol"}]}`)
		default:
			w.Header().Set("X-Models-Etag", turnHint)
			w.Header().Set("Content-Type", "text/event-stream")
			_, _ = io.WriteString(w, "data: {\"type\":\"response.output_text.delta\",\"output_index\":0,\"delta\":\"answer\"}\n\n")
			_, _ = io.WriteString(w, "data: {\"type\":\"response.completed\",\"response\":{\"id\":\"synthetic\",\"status\":\"completed\",\"output\":[],\"usage\":{\"input_tokens\":11,\"output_tokens\":7}}}\n\n")
		}
	}
}

func codexCatalogTestService(t *testing.T, handler http.HandlerFunc) *Service {
	t.Helper()
	server := httptest.NewServer(handler)
	t.Cleanup(server.Close)
	client := openai.NewClient("weave-capacity", server.URL)
	client.SetCodexBaseURL(server.URL)
	return withHMMPorts(NewService(staticRouter{decision: router.Decision{Provider: providers.ProviderOpenAI, Model: codexCoveredModel, Reason: "test"}}, dispatch.NewClients(map[string]providers.Client{providers.ProviderOpenAI: client}), nil, nil, false, providers.ProviderOpenAI, codexCoveredModel, nil)).
		WithDeploymentKeyedProviders(map[string]struct{}{providers.ProviderOpenAI: {}})
}

func codexTurnHint(t *testing.T, svc *Service, ctx context.Context) string {
	t.Helper()
	rec := httptest.NewRecorder()
	ctx = credentials.WithManagedSubscriptionUsage(context.WithValue(ctx, requestcontext.InstallationIDContextKey{}, "11111111-1111-1111-1111-111111111111"))
	require.NoError(t, svc.ProxyOpenAIResponses(ctx, []byte(syntheticCatalogTurn), rec, codexSubHTTPRequest(ctx, "/v1/responses", syntheticCatalogTurn)))
	require.Contains(t, rec.Body.String(), "answer")
	return rec.Header().Get(providers.CodexCatalogETagHeader)
}

func TestCodexCatalogETagMatchesTurnHint(t *testing.T) {
	internal := requestcontext.WithServingIdentity(context.Background(), requestcontext.ServingIdentity{
		Target: string(policyregistry.TargetInternal), Plan: string(entitlement.PlanBoost), ReleaseID: "release", BindingID: "binding", CredentialIdentity: "credential",
	})
	blind := context.WithValue(context.Background(), auth.BlindExperimentContextKey{}, auth.BlindExperimentState{Active: true, Arm: auth.BlindExperimentArmRouterOn})
	headers := codexSubHTTPRequest(t.Context(), "/v1/codex/models", "").Header
	seen := map[string]string{}
	for name, ctx := range map[string]context.Context{"subscriber": context.Background(), "internal": internal, "blind": blind} {
		svc := codexCatalogTestService(t, serveSyntheticCodexCatalog(`W/"v1"`, `W/"v1"`))
		catalog, err := svc.CodexSelectionCatalog(ctx, headers, "0.180.0")
		require.NoError(t, err)
		require.NotEmpty(t, catalog.ETag, name)
		assert.Equal(t, catalog.ETag, codexTurnHint(t, svc, ctx), name)
		assert.NotContains(t, seen, catalog.ETag, "%s catalog has different routing models", name)
		seen[catalog.ETag] = name

		changed := codexCatalogTestService(t, serveSyntheticCodexCatalog(`W/"v1"`, `W/"v2"`))
		changedHint := codexTurnHint(t, changed, ctx)
		assert.NotEmpty(t, changedHint, name)
		assert.NotEqual(t, catalog.ETag, changedHint, "%s must still learn about a changed catalog", name)
	}
	assert.NotContains(t, seen, `W/"v1"`, "an unscoped tag from an older instance must not confirm any catalog")
}

func TestCodexCatalogHintForcesRefreshWhenAnotherSeatServes(t *testing.T) {
	var servedBearer atomic.Value
	upstream := serveSyntheticCodexCatalog(`W/"caller"`, `W/"seat"`)
	svc := codexCatalogTestService(t, func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/wham/usage" {
			servedBearer.Store(r.Header.Get("Authorization"))
		}
		upstream(w, r)
	}).WithManagedSubscriptions(&cyclingSubscriptionLeaser{scriptedSubscriptionLeaser: scriptedSubscriptionLeaser{leases: []subscriptions.Lease{
		{AccountID: "first", AccessToken: "first-seat", ProviderAccount: "first-provider"},
	}}})
	ctx := credentials.WithManagedSubscriptionCandidates(managedSubscriptionContext(auth.SubscriptionProviderCodex), []*auth.SubscriptionAccount{
		{ID: "first", Provider: auth.SubscriptionProviderCodex, State: auth.SubscriptionAccountStateActive, Enabled: true},
	})
	assert.Equal(t, `W/"refresh"`, codexTurnHint(t, svc, ctx), "another seat cannot confirm or name the caller's catalog")
	assert.Equal(t, "Bearer first-seat", servedBearer.Load())
}

func TestCodexBundledCatalogHasNoETag(t *testing.T) {
	svc := codexCatalogTestService(t, func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusUnauthorized) })
	catalog, err := svc.CodexSelectionCatalog(context.Background(), codexSubHTTPRequest(t.Context(), "/v1/codex/models", "").Header, "0.180.0")
	require.NoError(t, err)
	assert.NotEmpty(t, catalog.Body)
	assert.Empty(t, catalog.ETag, "a fallback list must be replaced on the next turn hint")
}
