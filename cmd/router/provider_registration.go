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

func registerDirectVendorProviders(
	providerMap map[string]providers.Client,
	envKeyedProviders map[string]struct{},
	logger *slog.Logger,
	byokOnly bool,
	discoveryHTTPClient *http.Client,
) {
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

	registerAIMLAPIProvider(providerMap, envKeyedProviders, logger, byokOnly, discoveryHTTPClient)
}

func registerAIMLAPIProvider(
	providerMap map[string]providers.Client,
	envKeyedProviders map[string]struct{},
	logger *slog.Logger,
	byokOnly bool,
	discoveryHTTPClient *http.Client,
) {
	registerDeploymentKeyedProvider(providerMap, envKeyedProviders, logger,
		providers.ProviderAIMLAPI, "AI/ML API", "AIMLAPI_API_KEY", config.GetOr("AIMLAPI_BASE_URL", openaiCompatProvider.AIMLAPIBaseURL), byokOnly,
		func(key, baseURL string) providers.Client {
			return openaiCompatProvider.NewClientWithModelIDMap(key, baseURL, upstreamIDsForProvider(providers.ProviderAIMLAPI), openaiCompatProvider.WithModelListHTTPClient(discoveryHTTPClient))
		})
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
