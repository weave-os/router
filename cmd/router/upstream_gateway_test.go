package main

import (
	"fmt"
	"log/slog"
	"net/http/httptest"
	"testing"

	"weave-os/router/internal/oidcjwks"
	"weave-os/router/internal/providers/httputil"

	"github.com/stretchr/testify/require"
)

func TestUpstreamGatewayBlocksPrivateOIDCDiscovery(t *testing.T) {
	issuer := httptest.NewTLSServer(nil)
	defer issuer.Close()
	t.Setenv("ROUTER_MODEL_DISCOVERY_PRIVATE_ORIGINS", issuer.URL)
	t.Setenv("ROUTER_UPSTREAM_GATEWAY_ISSUERS", fmt.Sprintf(
		`[{"issuer_url":%q,"audience":"router","subjects":["gateway"],"session_issuer_kid":"test"}]`, issuer.URL))

	_, keys := upstreamGatewayIssuers(slog.Default())
	require.NotNil(t, keys)
	_, err := keys.VerificationKey(t.Context(), issuer.URL, "test")
	require.ErrorIs(t, err, oidcjwks.ErrFetch)
	require.ErrorIs(t, err, httputil.ErrRestrictedDestination)
}
