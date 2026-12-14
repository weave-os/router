package proxy

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"weave-os/router/internal/providers"
)

func TestCompactRouteModelName_PrefersInstallationThenServingGatewayThenCatalogID(t *testing.T) {
	gateways := map[string]map[string]string{
		providers.ProviderOpenAIGateway:    {testSol: "gateway-sol"},
		providers.ProviderAnthropicGateway: {testOpus: "gateway-opus"},
	}

	assert.Equal(t, "installation-sol", CompactRouteModelName(map[string]string{testSol: "installation-sol"}, gateways, providers.ProviderOpenAIGateway, testSol))
	assert.Equal(t, "gateway-sol", CompactRouteModelName(nil, gateways, providers.ProviderOpenAIGateway, testSol))
	assert.Equal(t, testOpus, CompactRouteModelName(nil, gateways, providers.ProviderOpenAIGateway, testOpus))
	assert.Equal(t, testSol, CompactRouteModelName(nil, gateways, providers.ProviderOpenAI, testSol))
}

func TestCompactRouteModelName_ReturnsTheCatalogIDForAGatewayNameItCannotTakeBack(t *testing.T) {
	cases := map[string]struct {
		installation map[string]string
		gateways     map[string]map[string]string
	}{
		"installation name of another model": {
			installation: map[string]string{testOpus: "Shared.Name"},
			gateways:     map[string]map[string]string{providers.ProviderOpenAIGateway: {testSol: "shared-name"}},
		},
		"name another gateway key uses": {
			gateways: map[string]map[string]string{
				providers.ProviderOpenAIGateway:    {testSol: "shared-name"},
				providers.ProviderAnthropicGateway: {testOpus: "shared-name"},
			},
		},
		"name of another catalog model": {
			gateways: map[string]map[string]string{providers.ProviderOpenAIGateway: {testSol: testTerra}},
		},
		"comma": {
			gateways: map[string]map[string]string{providers.ProviderOpenAIGateway: {testSol: "gateway,sol"}},
		},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			assert.Equal(t, testSol, CompactRouteModelName(tc.installation, tc.gateways, providers.ProviderOpenAIGateway, testSol))
		})
	}
}

func TestCompactRouteModelName_KeepsGatewayNamesThatDifferOnlyByEffortSuffix(t *testing.T) {
	gateways := map[string]map[string]string{providers.ProviderOpenAIGateway: {testSol: "gateway-model:high", testTerra: "gateway-model:low"}}

	assert.Equal(t, "gateway-model:high", CompactRouteModelName(nil, gateways, providers.ProviderOpenAIGateway, testSol))
	assert.Equal(t, "gateway-model:low", CompactRouteModelName(nil, gateways, providers.ProviderOpenAIGateway, testTerra))

	got, err := ParseAllowedModelsHeader("gateway-model:high", nil, nil, gateways)
	require.NoError(t, err)
	assert.Equal(t, []string{testSol}, got.Effective)
	_, err = ParseAllowedModelsHeader("Gateway.Model", nil, nil, gateways)
	assert.Error(t, err)
}

func TestParseAllowedModelsHeader_TakesBackEveryNameAGatewayKeyGivesOneModel(t *testing.T) {
	gateways := map[string]map[string]string{
		providers.ProviderOpenAIGateway:    {testSol: "openai-gateway-sol"},
		providers.ProviderAnthropicGateway: {testSol: "anthropic-gateway-sol"},
	}
	for _, name := range []string{"openai-gateway-sol", "anthropic-gateway-sol"} {
		got, err := ParseAllowedModelsHeader(name, nil, nil, gateways)
		require.NoError(t, err, name)
		assert.Equal(t, []string{testSol}, got.Effective, name)
	}
}

func TestParseAllowedModelsHeader_SharedGatewayNameDoesNotFoldToAThirdModel(t *testing.T) {
	gateways := map[string]map[string]string{
		providers.ProviderOpenAIGateway:    {testSol: "shared-name", testTerra: "shared-name"},
		providers.ProviderAnthropicGateway: {testOpus: "shared-name:high"},
	}

	assert.Equal(t, "shared-name:high", CompactRouteModelName(nil, gateways, providers.ProviderAnthropicGateway, testOpus))
	got, err := ParseAllowedModelsHeader("shared-name:high", nil, nil, gateways)
	require.NoError(t, err)
	assert.Equal(t, []string{testOpus}, got.Effective)
	_, err = ParseAllowedModelsHeader("shared-name", nil, nil, gateways)
	assert.Error(t, err)
}
