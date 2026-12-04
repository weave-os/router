package auth

import (
	"testing"

	"github.com/stretchr/testify/assert"
)

func TestMergeUpstreamGatewayIssuers_RetiresShadowedSessionBinding(t *testing.T) {
	env := []UpstreamGatewayIssuer{{Issuer: "example-gateway", SessionIssuerKID: "env-kid"}}
	stored := []storedUpstreamGatewayIssuer{{issuer: UpstreamGatewayIssuer{Issuer: "example-gateway", SessionIssuerKID: "stored-kid"}}}

	merged, retired := mergeUpstreamGatewayIssuers(env, stored)
	assert.Equal(t, []string{"stored-kid"}, sessionIssuerKIDs(merged))
	assert.Contains(t, retired, "env-kid", "sessions minted under the replaced env binding are rejected, not served as plain sessions")

	stored[0].disabled = true
	_, retired = mergeUpstreamGatewayIssuers(env, stored)
	assert.ElementsMatch(t, []string{"env-kid", "stored-kid"}, retired)
}

func sessionIssuerKIDs(issuers []UpstreamGatewayIssuer) []string {
	kids := make([]string, 0, len(issuers))
	for _, issuer := range issuers {
		kids = append(kids, issuer.SessionIssuerKID)
	}
	return kids
}
