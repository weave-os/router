package main

import (
	"log/slog"
	"net/http"

	"weave-os/router/internal/config"
	"weave-os/router/internal/providers"
	"weave-os/router/internal/providers/anthropic"
	openaiCompatProvider "weave-os/router/internal/providers/openaicompat"
)

type dualSurfaceProviderSpec struct {
	openAIProvider    string
	anthropicProvider string
	displayName       string
	keyEnvVar         string
	openAIBaseURL     string
	messagesBaseURL   string
}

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

func registerDualSurfaceProvider(
	providerMap map[string]providers.Client,
	envKeyedProviders map[string]struct{},
	logger *slog.Logger,
	byokOnly bool,
	discoveryHTTPClient *http.Client,
	spec dualSurfaceProviderSpec,
) {
	registerDeploymentKeyedProvider(providerMap, envKeyedProviders, logger,
		spec.openAIProvider, spec.displayName, spec.keyEnvVar, spec.openAIBaseURL, byokOnly,
		func(key, baseURL string) providers.Client {
			return openaiCompatProvider.NewClientWithModelIDMap(key, baseURL, upstreamIDsForProvider(spec.openAIProvider), openaiCompatProvider.WithModelListHTTPClient(discoveryHTTPClient))
		})

	anthropicKey := ""
	if !byokOnly {
		anthropicKey = config.GetOr(providers.APIKeyEnvVar(spec.anthropicProvider), "")
	}
	providerMap[spec.anthropicProvider] = anthropic.NewClient(
		anthropicKey, spec.messagesBaseURL,
		anthropic.WithAuthScheme(anthropic.AuthBearer),
		anthropic.WithModelListHTTPClient(discoveryHTTPClient)).
		WithModelIDMap(upstreamIDsForProvider(spec.anthropicProvider))
	if anthropicKey != "" {
		envKeyedProviders[spec.anthropicProvider] = struct{}{}
		logger.Info(spec.displayName+" Anthropic provider enabled", "base_url", spec.messagesBaseURL)
	} else {
		logger.Info(spec.displayName+" Anthropic provider registered (BYOK only — set "+spec.keyEnvVar+" for deployment-level use)", "base_url", spec.messagesBaseURL)
	}
}

func registerConcentrateProviders(
	providerMap map[string]providers.Client,
	envKeyedProviders map[string]struct{},
	logger *slog.Logger,
	byokOnly bool,
	discoveryHTTPClient *http.Client,
) {
	registerDualSurfaceProvider(providerMap, envKeyedProviders, logger, byokOnly, discoveryHTTPClient, dualSurfaceProviderSpec{
		openAIProvider:    providers.ProviderConcentrate,
		anthropicProvider: providers.ProviderConcentrateAnthropic,
		displayName:       "Concentrate",
		keyEnvVar:         "CONCENTRATE_API_KEY",
		openAIBaseURL:     config.GetOr("CONCENTRATE_BASE_URL", openaiCompatProvider.ConcentrateBaseURL),
		messagesBaseURL:   config.GetOr("CONCENTRATE_MESSAGES_BASE_URL", anthropic.ConcentrateMessagesBaseURL),
	})
}

func registerScenepondProviders(
	providerMap map[string]providers.Client,
	envKeyedProviders map[string]struct{},
	logger *slog.Logger,
	byokOnly bool,
	discoveryHTTPClient *http.Client,
) {
	registerDualSurfaceProvider(providerMap, envKeyedProviders, logger, byokOnly, discoveryHTTPClient, dualSurfaceProviderSpec{
		openAIProvider:    providers.ProviderScenepond,
		anthropicProvider: providers.ProviderScenepondAnthropic,
		displayName:       "Scenepond",
		keyEnvVar:         "SCENEPOND_API_KEY",
		openAIBaseURL:     config.GetOr("SCENEPOND_BASE_URL", openaiCompatProvider.ScenepondBaseURL),
		messagesBaseURL:   config.GetOr("SCENEPOND_MESSAGES_BASE_URL", anthropic.ScenepondMessagesBaseURL),
	})
}

func registerWaferProviders(
	providerMap map[string]providers.Client,
	envKeyedProviders map[string]struct{},
	logger *slog.Logger,
	byokOnly bool,
	discoveryHTTPClient *http.Client,
) {
	waferBaseURL := config.GetOr("WAFER_BASE_URL", openaiCompatProvider.WaferBaseURL)
	registerDeploymentKeyedProvider(providerMap, envKeyedProviders, logger,
		providers.ProviderWafer, "Wafer", "WAFER_API_KEY", waferBaseURL, byokOnly,
		func(key, baseURL string) providers.Client {
			return openaiCompatProvider.NewClientWithModelIDMap(key, baseURL, upstreamIDsForProvider(providers.ProviderWafer), openaiCompatProvider.WithModelListHTTPClient(discoveryHTTPClient)).
				WithProtectedHeaders(http.Header{"Wafer-ZDR": []string{"required"}})
		})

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
