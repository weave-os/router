package main

import (
	"context"
	"net/http"
	"net/http/httptest"
	"net/url"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"weave-os/router/internal/providers"
	"weave-os/router/internal/providers/httputil"
	openaiCompatProvider "weave-os/router/internal/providers/openaicompat"
	"weave-os/router/internal/router/catalog"
)

func TestAIMLAPIDefaultBaseURLIsExactHost(t *testing.T) {
	u, err := url.Parse(openaiCompatProvider.AIMLAPIBaseURL)
	require.NoError(t, err)
	assert.Equal(t, "https", u.Scheme)
	assert.Equal(t, "api.aimlapi.com", u.Host)
	assert.Equal(t, "/v1", u.Path)
	assert.Equal(t, "AIMLAPI_API_KEY", providers.APIKeyEnvVar(providers.ProviderAIMLAPI))
}

// The key must reach only the configured AI/ML API origin, never a host the
// upstream redirects to.
func TestAIMLAPIClientDoesNotLeakKeyOnRedirect(t *testing.T) {
	var foreignAuth string
	var foreignHit bool
	foreign := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		foreignHit = true
		foreignAuth = r.Header.Get("Authorization")
		_, _ = w.Write([]byte(`{"data":[{"id":"leaked"}]}`))
	}))
	defer foreign.Close()

	var originAuth string
	origin := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		originAuth = r.Header.Get("Authorization")
		w.Header().Set("Location", foreign.URL+"/models")
		w.WriteHeader(http.StatusFound)
	}))
	defer origin.Close()

	discovery, err := httputil.NewModelDiscoveryClient(origin.URL)
	require.NoError(t, err)
	c := openaiCompatProvider.NewClientWithModelIDMap("test-aimlapi-key", origin.URL,
		upstreamIDsForProvider(providers.ProviderAIMLAPI), openaiCompatProvider.WithModelListHTTPClient(discovery))
	_, err = c.ListModels(context.Background())

	// The refusal must be the discovery client's transport failure, the same
	// signal every OpenAI-compatible roster fetch raises on a redirect, and the
	// foreign origin must never be contacted.
	require.ErrorIs(t, err, providers.ErrModelDiscoveryTransport)
	assert.Equal(t, "Bearer test-aimlapi-key", originAuth)
	assert.False(t, foreignHit, "AI/ML API client followed a cross-host redirect")
	assert.Empty(t, foreignAuth, "AI/ML API key forwarded to a redirect target")
}

func TestAIMLAPIBindingsDoNotChangeExistingRouting(t *testing.T) {
	bound := 0
	for _, m := range catalog.Models {
		idx := -1
		others := map[string]struct{}{}
		for i, b := range m.Providers {
			if b.Provider == providers.ProviderAIMLAPI {
				idx = i
				continue
			}
			others[b.Provider] = struct{}{}
		}
		if idx < 0 {
			continue
		}
		bound++
		// AI/ML API bindings are composed after the Concentrate bindings
		// (and before subscription-only overflow), so among routable
		// bindings AI/ML API stays last and never displaces a provider an
		// installation already had.
		routable := catalog.RoutableBindings(m)
		require.NotEmpty(t, routable, m.ID)
		assert.Equalf(t, providers.ProviderAIMLAPI, routable[len(routable)-1].Provider, "%s: AI/ML API should follow all existing routable bindings", m.ID)

		without, ok := catalog.ResolveBinding(m.ID, others)
		require.Truef(t, ok, "%s resolves without AI/ML API", m.ID)
		with := map[string]struct{}{providers.ProviderAIMLAPI: {}}
		for p := range others {
			with[p] = struct{}{}
		}
		got, ok := catalog.ResolveBinding(m.ID, with)
		require.True(t, ok)
		assert.Equalf(t, without.Provider, got.Provider, "%s: enabling AI/ML API changed the chosen provider", m.ID)

		only, ok := catalog.ResolveBinding(m.ID, map[string]struct{}{providers.ProviderAIMLAPI: {}})
		require.Truef(t, ok, "%s resolves with only AI/ML API", m.ID)
		assert.Equal(t, providers.ProviderAIMLAPI, only.Provider)
	}
	assert.Equal(t, 5, bound)
	// AI/ML API serves the catalog IDs as-is, so no rewrite map is built.
	assert.Nil(t, upstreamIDsForProvider(providers.ProviderAIMLAPI))
}
