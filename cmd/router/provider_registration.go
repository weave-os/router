package main

import (
	"log/slog"
	"net/http"

	"weave-os/router/internal/config"
	"weave-os/router/internal/providers"
	"weave-os/router/internal/providers/anthropic"
	openaiCompatProvider "weave-os/router/internal/providers/openaicompat"
)

func registerDeploymentKeyedProvider(
	providerMap map[string]providers.Client,
	envKeyedProviders map[string]struct{},
	logger *slog.Logger,
	name, displayName, keyEnvVar, baseURL string,
	byokOnly bool,
	newClient func(key, baseURL string) providers.Client,
	extraLogAttrs ...any,
) {
	key := ""
	if !byokOnly {
		key = config.GetOr(keyEnvVar, "")
	}
	providerMap[name] = newClient(key, baseURL)
	switch {
	case byokOnly:
		logger.Info(displayName+" provider enabled (BYOK only)", "base_url", baseURL)
	case key != "":
		envKeyedProviders[name] = struct{}{}
		logger.Info(displayName+" provider enabled", append([]any{"base_url", baseURL}, extraLogAttrs...)...)
	default:
		logger.Info(displayName+" provider registered (BYOK only — set "+keyEnvVar+" for deployment-level use)", "base_url", baseURL)
	}
}

func registerOpenAICompatProviders(
	providerMap map[string]providers.Client,
	envKeyedProviders map[string]struct{},
	logger *slog.Logger,
	byokOnly bool,
	discoveryHTTPClient *http.Client,
) {
	{
		trustedRouterBaseURL := config.GetOr("TRUSTEDROUTER_BASE_URL", openaiCompatProvider.TrustedRouterBaseURL)
		registerDeploymentKeyedProvider(providerMap, envKeyedProviders, logger,
			providers.ProviderTrustedRouter, "TrustedRouter", "TRUSTEDROUTER_API_KEY", trustedRouterBaseURL, byokOnly,
			func(key, baseURL string) providers.Client {
				return openaiCompatProvider.NewClientWithModelIDMap(key, baseURL, upstreamIDsForProvider(providers.ProviderTrustedRouter), openaiCompatProvider.WithModelListHTTPClient(discoveryHTTPClient))
			})
	}

	{
		fireworksBaseURL := config.GetOr("FIREWORKS_BASE_URL", openaiCompatProvider.FireworksBaseURL)
		registerDeploymentKeyedProvider(providerMap, envKeyedProviders, logger,
			providers.ProviderFireworks, "Fireworks", "FIREWORKS_API_KEY", fireworksBaseURL, byokOnly,
			func(key, baseURL string) providers.Client {
				return openaiCompatProvider.NewClientWithModelIDMap(key, baseURL, upstreamIDsForProvider(providers.ProviderFireworks), openaiCompatProvider.WithModelListHTTPClient(discoveryHTTPClient))
			})
	}

	{
		deepInfraBaseURL := config.GetOr("DEEPINFRA_BASE_URL", openaiCompatProvider.DeepInfraBaseURL)
		registerDeploymentKeyedProvider(providerMap, envKeyedProviders, logger,
			providers.ProviderDeepInfra, "DeepInfra", "DEEPINFRA_API_KEY", deepInfraBaseURL, byokOnly,
			func(key, baseURL string) providers.Client {
				return openaiCompatProvider.NewClientWithModelIDMap(key, baseURL, upstreamIDsForProvider(providers.ProviderDeepInfra), openaiCompatProvider.WithModelListHTTPClient(discoveryHTTPClient))
			})
	}

	{
		makoraBaseURL := config.GetOr("MAKORA_BASE_URL", openaiCompatProvider.MakoraBaseURL)
		registerDeploymentKeyedProvider(providerMap, envKeyedProviders, logger,
			providers.ProviderMakora, "Makora", "MAKORA_API_KEY", makoraBaseURL, byokOnly,
			func(key, baseURL string) providers.Client {
				return openaiCompatProvider.NewClientWithModelIDMap(key, baseURL, upstreamIDsForProvider(providers.ProviderMakora), openaiCompatProvider.WithModelListHTTPClient(discoveryHTTPClient))
			})
	}

	{
		togetherBaseURL := config.GetOr("TOGETHER_BASE_URL", openaiCompatProvider.TogetherBaseURL)
		registerDeploymentKeyedProvider(providerMap, envKeyedProviders, logger,
			providers.ProviderTogether, "Together", "TOGETHER_API_KEY", togetherBaseURL, byokOnly,
			func(key, baseURL string) providers.Client {
				return openaiCompatProvider.NewClientWithModelIDMap(key, baseURL, upstreamIDsForProvider(providers.ProviderTogether), openaiCompatProvider.WithModelListHTTPClient(discoveryHTTPClient))
			})
	}

	{
		minimaxRegion := config.GetOr("MINIMAX_REGION", "global")
		minimaxBaseURL := config.GetOr("MINIMAX_BASE_URL", openaiCompatProvider.MiniMaxBaseURL(minimaxRegion))
		registerDeploymentKeyedProvider(providerMap, envKeyedProviders, logger,
			providers.ProviderMiniMax, "MiniMax", "MINIMAX_API_KEY", minimaxBaseURL, byokOnly,
			func(key, baseURL string) providers.Client {
				return openaiCompatProvider.NewClientWithModelIDMap(key, baseURL, upstreamIDsForProvider(providers.ProviderMiniMax), openaiCompatProvider.WithModelListHTTPClient(discoveryHTTPClient))
			})
	}

	{
		xaiBaseURL := config.GetOr("XAI_BASE_URL", openaiCompatProvider.XAIBaseURL)
		registerDeploymentKeyedProvider(providerMap, envKeyedProviders, logger,
			providers.ProviderXAI, "XAI", "XAI_API_KEY", xaiBaseURL, byokOnly,
			func(key, baseURL string) providers.Client {
				return openaiCompatProvider.NewClient(key, baseURL, openaiCompatProvider.WithModelListHTTPClient(discoveryHTTPClient))
			})
	}

	{
		metaBaseURL := config.GetOr("META_BASE_URL", openaiCompatProvider.MetaBaseURL)
		registerDeploymentKeyedProvider(providerMap, envKeyedProviders, logger,
			providers.ProviderMeta, "Meta", "META_API_KEY", metaBaseURL, byokOnly,
			func(key, baseURL string) providers.Client {
				return openaiCompatProvider.NewClient(key, baseURL, openaiCompatProvider.WithModelListHTTPClient(discoveryHTTPClient))
			})
	}

	{
		waferBaseURL := config.GetOr("WAFER_BASE_URL", openaiCompatProvider.WaferBaseURL)
		registerDeploymentKeyedProvider(providerMap, envKeyedProviders, logger,
			providers.ProviderWafer, "Wafer", "WAFER_API_KEY", waferBaseURL, byokOnly,
			func(key, baseURL string) providers.Client {
				return openaiCompatProvider.NewClientWithModelIDMap(key, baseURL, upstreamIDsForProvider(providers.ProviderWafer), openaiCompatProvider.WithModelListHTTPClient(discoveryHTTPClient)).
					WithProtectedHeaders(http.Header{"Wafer-ZDR": []string{"required"}})
			})
	}
}

func registerConcentrateProviders(
	providerMap map[string]providers.Client,
	envKeyedProviders map[string]struct{},
	logger *slog.Logger,
	byokOnly bool,
	discoveryHTTPClient *http.Client,
) {
	{
		registerDeploymentKeyedProvider(providerMap, envKeyedProviders, logger,
			providers.ProviderConcentrate, "Concentrate", "CONCENTRATE_API_KEY", config.GetOr("CONCENTRATE_BASE_URL", openaiCompatProvider.ConcentrateBaseURL), byokOnly,
			func(key, baseURL string) providers.Client {
				return openaiCompatProvider.NewClientWithModelIDMap(key, baseURL, upstreamIDsForProvider(providers.ProviderConcentrate), openaiCompatProvider.WithModelListHTTPClient(discoveryHTTPClient))
			})
	}

	{
		concentrateAnthropicKey := ""
		if !byokOnly {
			concentrateAnthropicKey = config.GetOr(providers.APIKeyEnvVar(providers.ProviderConcentrateAnthropic), "")
		}
		concentrateMessagesBaseURL := config.GetOr("CONCENTRATE_MESSAGES_BASE_URL", anthropic.ConcentrateMessagesBaseURL)
		providerMap[providers.ProviderConcentrateAnthropic] = anthropic.NewClient(
			concentrateAnthropicKey, concentrateMessagesBaseURL,
			anthropic.WithAuthScheme(anthropic.AuthBearer),
			anthropic.WithModelListHTTPClient(discoveryHTTPClient)).
			WithModelIDMap(upstreamIDsForProvider(providers.ProviderConcentrateAnthropic))
		if concentrateAnthropicKey != "" {
			envKeyedProviders[providers.ProviderConcentrateAnthropic] = struct{}{}
			logger.Info("Concentrate Anthropic provider enabled", "base_url", concentrateMessagesBaseURL)
		} else {
			logger.Info("Concentrate Anthropic provider registered (BYOK only — set CONCENTRATE_API_KEY for deployment-level use)", "base_url", concentrateMessagesBaseURL)
		}
	}
}

func registerWaferAnthropicProvider(
	providerMap map[string]providers.Client,
	envKeyedProviders map[string]struct{},
	logger *slog.Logger,
	byokOnly bool,
	discoveryHTTPClient *http.Client,
) {
	{
		waferAnthropicKey := ""
		if !byokOnly {
			waferAnthropicKey = config.GetOr(providers.APIKeyEnvVar(providers.ProviderWaferAnthropic), "")
		}
		waferMessagesBaseURL := anthropic.WaferMessagesBaseURL
		providerMap[providers.ProviderWaferAnthropic] = anthropic.NewClient(
			waferAnthropicKey, waferMessagesBaseURL,
			anthropic.WithAuthScheme(anthropic.AuthBearer),
			anthropic.WithModelListHTTPClient(discoveryHTTPClient)).
			WithProtectedHeaders(http.Header{"Wafer-ZDR": []string{"required"}}).
			WithModelIDMap(upstreamIDsForProvider(providers.ProviderWaferAnthropic))
		if waferAnthropicKey != "" {
			envKeyedProviders[providers.ProviderWaferAnthropic] = struct{}{}
			logger.Info("Wafer Anthropic provider enabled", "base_url", waferMessagesBaseURL)
		} else {
			logger.Info("Wafer Anthropic provider registered (BYOK only — set WAFER_API_KEY for deployment-level use)", "base_url", waferMessagesBaseURL)
		}
	}
}
