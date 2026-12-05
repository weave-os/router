package auth

import (
	"testing"

	"github.com/stretchr/testify/assert"
)

func TestMergeUpstreamGatewayIssuers_RetiresShadowedSessionBinding(t *testing.T) {
	env := []UpstreamGatewayIssuer{{Issuer: "example-gateway", SessionIssuerKID: "env-kid", PublicKeys: []UpstreamGatewayPublicKey{{}}}}
	stored := []storedUpstreamGatewayIssuer{{issuer: UpstreamGatewayIssuer{Issuer: "example-gateway", SessionIssuerKID: "stored-kid"}}}

	merged, retired := mergeUpstreamGatewayIssuers(env, stored)
	assert.Equal(t, []string{"stored-kid"}, sessionIssuerKIDs(merged))
	assert.Contains(t, retired, "env-kid", "sessions minted under the replaced env binding are rejected, not served as plain sessions")

	stored[0].disabled = true
	_, retired = mergeUpstreamGatewayIssuers(env, stored)
	assert.ElementsMatch(t, []string{"env-kid", "stored-kid"}, retired)
}

func TestMergeUpstreamGatewayIssuers_KeepsRejectingReplacedStoredBindings(t *testing.T) {
	stored := []storedUpstreamGatewayIssuer{{
		issuer:                   UpstreamGatewayIssuer{Issuer: "example-gateway", SessionIssuerKID: "current-kid"},
		retiredSessionIssuerKIDs: []string{"previous-kid"},
	}}

	merged, retired := mergeUpstreamGatewayIssuers(nil, stored)
	assert.Equal(t, []string{"current-kid"}, sessionIssuerKIDs(merged))
	assert.Equal(t, []string{"previous-kid"}, retired)
}

func TestMergeUpstreamGatewayIssuers_NeverShadowsAnOIDCIssuer(t *testing.T) {
	oidc := UpstreamGatewayIssuer{Issuer: "https://idp.example", SessionIssuerKID: "oidc-kid"}
	stored := []storedUpstreamGatewayIssuer{{issuer: UpstreamGatewayIssuer{Issuer: "https://idp.example", SessionIssuerKID: "stored-kid", storeManaged: true}}}

	merged, retired := mergeUpstreamGatewayIssuers([]UpstreamGatewayIssuer{oidc}, stored)
	assert.Equal(t, []string{"oidc-kid"}, sessionIssuerKIDs(merged))
	assert.Equal(t, []string{"stored-kid"}, retired, "sessions bound to the ignored stored row are rejected, not served as plain sessions")
}

func TestMergeUpstreamGatewayIssuers_DisabledStoredRowRejectsAnOIDCIssuer(t *testing.T) {
	oidc := UpstreamGatewayIssuer{Issuer: "https://idp.example", SessionIssuerKID: "oidc-kid"}
	stored := []storedUpstreamGatewayIssuer{{issuer: UpstreamGatewayIssuer{Issuer: "https://idp.example", SessionIssuerKID: "stored-kid", storeManaged: true}, disabled: true}}

	merged, retired := mergeUpstreamGatewayIssuers([]UpstreamGatewayIssuer{oidc}, stored)
	assert.Empty(t, merged, "a stored disable cuts off the issuer even when env serves it over OIDC")
	assert.ElementsMatch(t, []string{"stored-kid", "oidc-kid"}, retired)
}

func sessionIssuerKIDs(issuers []UpstreamGatewayIssuer) []string {
	kids := make([]string, 0, len(issuers))
	for _, issuer := range issuers {
		kids = append(kids, issuer.SessionIssuerKID)
	}
	return kids
}
