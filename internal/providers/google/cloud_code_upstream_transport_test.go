package google

import (
	"net/http"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestCloudCodeUpstreamUsesTheRouterEgressTransport(t *testing.T) {
	t.Setenv("HTTPS_PROXY", "http://ambient-proxy.invalid:3128")
	upstream, err := NewCloudCodeUpstream(CloudCodeBaseURL)
	require.NoError(t, err)
	transport, ok := upstream.proxy.Transport.(*http.Transport)
	require.True(t, ok, "Cloud Code must not fall back to http.DefaultTransport")
	assert.Nil(t, transport.Proxy, "ambient HTTPS_PROXY must not apply unless the router egress config sets a proxy")
}
