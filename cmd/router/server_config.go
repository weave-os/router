package main

import (
	"fmt"
	"os"
	"strings"

	"weave-os/router/internal/api/admin"
	"weave-os/router/internal/config"
	"weave-os/router/internal/internalauth"
	"weave-os/router/internal/providers"
	"weave-os/router/internal/router"
	"weave-os/router/internal/server"
	"weave-os/router/internal/server/middleware"
)

func init() {
	middleware.Configure(middlewareConfigFromEnv())
}

func withEnvServerConfig(features server.Features, defaultStrategy router.Strategy) server.Features {
	features.DefaultStrategy = defaultStrategy
	cfg, err := internalAuthFromEnv()
	if err != nil {
		panic(fmt.Sprintf("invalid internal caller configuration: %v", err))
	}
	features.InternalAuth = cfg
	features.Admin = adminConfigFromEnv()
	features.UIDisabled = !uiEnabledFromEnv()
	return features
}

func defaultStrategyFromEnv() (router.Strategy, error) {
	return server.ParseDefaultStrategy(os.Getenv("ROUTER_DEFAULT_STRATEGY"))
}

func internalAuthConfiguredFromEnv() bool {
	raw := strings.TrimSpace(os.Getenv("ROUTER_INTERNAL_CALLERS"))
	token := strings.TrimSpace(os.Getenv("ROUTER_INTERNAL_SERVICE_TOKEN"))
	admin := strings.TrimSpace(os.Getenv("ROUTER_INTERNAL_ADMIN_TOKEN"))
	if raw == "" && token == "" && admin == "" {
		return false
	}
	cfg, err := internalAuthFromEnv()
	if err != nil {
		return true
	}
	return cfg.Enabled()
}

func internalAuthFromEnv() (internalauth.Config, error) {
	return internalauth.Parse(
		os.Getenv("ROUTER_INTERNAL_CALLERS"),
		os.Getenv("ROUTER_INTERNAL_ADMIN_TOKEN"),
		os.Getenv("ROUTER_INTERNAL_SERVICE_TOKEN"),
		os.Getenv("ROUTER_INTERNAL_SCOPE_INSTALLATION_ID"),
	)
}

func adminConfigFromEnv() admin.Config {
	return admin.Config{
		CookieInsecure:           os.Getenv("ROUTER_COOKIE_INSECURE") == "true",
		StickyDecisionTTL:        config.GetOr("ROUTER_STICKY_DECISION_TTL_MS", "0"),
		OtelEnabled:              config.GetOr("OTEL_EXPORTER_OTLP_ENDPOINT", "") != "",
		HasDeploymentProviderKey: deploymentProviderKeyFromEnv,
	}
}

func deploymentProviderKeyFromEnv(provider string) bool {
	return config.GetOr(providers.APIKeyEnvVar(provider), "") != ""
}

func middlewareConfigFromEnv() middleware.Config {
	return middleware.Config{
		InferenceOrganizationAllowlist: middleware.ParseOrganizationAllowlist(config.GetOr("ROUTER_INFERENCE_ORGANIZATION_ALLOWLIST", "")),
	}
}
