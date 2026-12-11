package main

import (
	"log/slog"
	"net/http"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"weave-os/router/internal/providers"
	openaiCompatProvider "weave-os/router/internal/providers/openaicompat"
	"weave-os/router/internal/router/catalog"
)

// registerExtensionsForTest runs the exact registration entrypoint main uses,
// with a discarding logger and a client that is never asked to dial.
func registerExtensionsForTest(t *testing.T, byokOnly bool) (map[string]providers.Client, map[string]struct{}) {
	t.Helper()

	providerMap := map[string]providers.Client{}
	envKeyedProviders := map[string]struct{}{}
	registerProviderExtensions(providerMap, envKeyedProviders, slog.New(slog.DiscardHandler), byokOnly, &http.Client{})

	return providerMap, envKeyedProviders
}

func orcaRouterClient(t *testing.T, providerMap map[string]providers.Client) *openaiCompatProvider.Client {
	t.Helper()
	client, ok := providerMap[providers.ProviderOrcaRouter].(*openaiCompatProvider.Client)
	require.Truef(t, ok, "%s must be registered as an *openaicompat.Client, got %T",
		providers.ProviderOrcaRouter, providerMap[providers.ProviderOrcaRouter])
	return client
}

func TestRegisterProviderExtensionsRegistersOrcaRouterAtDefaultBaseURL(t *testing.T) {
	t.Setenv("ORCAROUTER_API_KEY", "")
	t.Setenv("ORCAROUTER_BASE_URL", "")

	providerMap, _ := registerExtensionsForTest(t, false)

	assert.Equal(t, openaiCompatProvider.OrcaRouterBaseURL, orcaRouterClient(t, providerMap).BaseURL())
	assert.Contains(t, providerMap, providers.ProviderConcentrate,
		"the extension entrypoint must keep registering the providers it already owned")
}

func TestRegisterProviderExtensionsHonorsOrcaRouterBaseURLOverride(t *testing.T) {
	t.Setenv("ORCAROUTER_API_KEY", "")
	t.Setenv("ORCAROUTER_BASE_URL", "https://orcarouter.internal.example/v1")

	providerMap, _ := registerExtensionsForTest(t, false)

	assert.Equal(t, "https://orcarouter.internal.example/v1", orcaRouterClient(t, providerMap).BaseURL())
}

func TestRegisterProviderExtensionsEnvKeysOrcaRouterWhenDeploymentKeySet(t *testing.T) {
	t.Setenv("ORCAROUTER_API_KEY", "sk-test-orcarouter-deployment-key")
	t.Setenv("ORCAROUTER_BASE_URL", "")

	providerMap, envKeyedProviders := registerExtensionsForTest(t, false)

	require.NotNil(t, providerMap[providers.ProviderOrcaRouter])
	_, envKeyed := envKeyedProviders[providers.ProviderOrcaRouter]
	assert.True(t, envKeyed, "a set ORCAROUTER_API_KEY must make the deployment key usable")
}

func TestRegisterProviderExtensionsRoutesCatalogModelWithOnlyOrcaRouter(t *testing.T) {
	t.Setenv("ORCAROUTER_API_KEY", "sk-test-orcarouter-deployment-key")
	t.Setenv("ORCAROUTER_BASE_URL", "")
	t.Setenv("CONCENTRATE_API_KEY", "")

	_, envKeyedProviders := registerExtensionsForTest(t, false)

	require.Equal(t, map[string]struct{}{providers.ProviderOrcaRouter: {}}, envKeyedProviders)
	modelID := catalog.ModelIDGPT41Mini.String()
	binding, ok := catalog.ResolveBinding(modelID, envKeyedProviders)
	require.True(t, ok, "an OrcaRouter-only deployment must resolve a catalog model")
	assert.Equal(t, providers.ProviderOrcaRouter, binding.Provider)
	assert.Equal(t, "openai/gpt-4.1-mini", binding.UpstreamID)
	assert.Equal(t, catalog.Pricing{InputUSDPer1M: 0.40, OutputUSDPer1M: 1.60, CacheReadMultiplier: 0.25}, binding.Price)
	assert.Contains(t, catalog.RoutingTargetSet(envKeyedProviders), modelID)
}

// Without a deployment key the client is still registered so BYOK turns can
// reach it, but the deployment must not be able to spend a key it never set.
func TestRegisterProviderExtensionsLeavesOrcaRouterUnkeyedWithoutDeploymentKey(t *testing.T) {
	t.Setenv("ORCAROUTER_API_KEY", "")
	t.Setenv("ORCAROUTER_BASE_URL", "")

	providerMap, envKeyedProviders := registerExtensionsForTest(t, false)

	require.NotNil(t, providerMap[providers.ProviderOrcaRouter])
	_, envKeyed := envKeyedProviders[providers.ProviderOrcaRouter]
	assert.False(t, envKeyed, "no ORCAROUTER_API_KEY means the provider stays BYOK-only")
}

// byokOnly must never spend a deployment key even when one is configured: the
// client is still registered for BYOK turns, and the provider is not env-keyed.
func TestRegisterProviderExtensionsByokOnlyIgnoresOrcaRouterDeploymentKey(t *testing.T) {
	t.Setenv("ORCAROUTER_API_KEY", "sk-test-orcarouter-deployment-key")
	t.Setenv("ORCAROUTER_BASE_URL", "")

	providerMap, envKeyedProviders := registerExtensionsForTest(t, true)

	assert.Equal(t, openaiCompatProvider.OrcaRouterBaseURL, orcaRouterClient(t, providerMap).BaseURL())
	_, envKeyed := envKeyedProviders[providers.ProviderOrcaRouter]
	assert.False(t, envKeyed, "byokOnly must not admit a deployment key")
	assert.Empty(t, orcaRouterClient(t, providerMap).DeploymentPrincipal(), "byokOnly must not retain a deployment key")
}
