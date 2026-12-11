package main

import (
	"net/http"
	"net/http/httptest"
	"testing"

	"weave-os/router/internal/providers/httputil"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// The OIDC discovery and JWKS fetches must dial through the shared upstream
// transport so a managed deployment refuses a discovery or jwks_uri host that
// resolves to a loopback, private, link-local or metadata destination, exactly
// as it does for every provider adapter. Self-hosted deployments, where an
// internal issuer is expected, still reach a private address.
func TestUpstreamGatewayJWKSClientAppliesDeploymentEgressPolicy(t *testing.T) {
	issuer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusOK)
	}))
	defer issuer.Close()

	// Registered first so it runs last: after t.Setenv's own restore, this
	// rebuilds the package globals from the ambient environment init() saw.
	t.Cleanup(configureUpstreamHTTP)
	clearUpstreamHTTPEnv(t)
	configureUpstreamHTTP()

	// Self-hosted (the default): the loopback issuer is reachable, so an internal
	// OIDC issuer on a private address keeps working.
	resp, err := newUpstreamGatewayJWKSClient().Get(issuer.URL)
	require.NoError(t, err)
	_ = resp.Body.Close()
	assert.Equal(t, http.StatusOK, resp.StatusCode)

	// Managed: the same loopback issuer is refused at dial time before any request is sent.
	t.Setenv("ROUTER_DEPLOYMENT_MODE", "managed")
	configureUpstreamHTTP()
	resp, err = newUpstreamGatewayJWKSClient().Get(issuer.URL)
	if resp != nil {
		_ = resp.Body.Close()
	}
	require.Error(t, err)
	assert.ErrorIs(t, err, httputil.ErrRestrictedDestination)
}
