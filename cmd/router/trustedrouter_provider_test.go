package main

import (
	"io"
	"log/slog"
	"net/http"
	"testing"

	"github.com/stretchr/testify/assert"

	"weave-os/router/internal/providers"
	"weave-os/router/internal/server"
)

func TestRegisterOpenAICompatProviders_GatesTrustedRouterPlatformKey(t *testing.T) {
	t.Setenv("TRUSTEDROUTER_API_KEY", "sk-tr-test")

	for name, tc := range map[string]struct {
		mode            server.DeploymentMode
		byokOnly        bool
		platformEnabled string
		keyed           bool
	}{
		"self-hosted":         {mode: server.DeploymentModeSelfHosted, platformEnabled: "false", keyed: true},
		"managed":             {mode: server.DeploymentModeManaged, platformEnabled: "false"},
		"managed, opted in":   {mode: server.DeploymentModeManaged, platformEnabled: "true", keyed: true},
		"BYOK-only overrides": {mode: server.DeploymentModeManaged, byokOnly: true, platformEnabled: "true"},
	} {
		t.Run(name, func(t *testing.T) {
			t.Setenv("ROUTER_TRUSTEDROUTER_PLATFORM_ENABLED", tc.platformEnabled)
			clients := map[string]providers.Client{}
			keyed := map[string]struct{}{}

			registerOpenAICompatProviders(clients, keyed, slog.New(slog.NewTextHandler(io.Discard, nil)),
				tc.byokOnly, tc.mode, http.DefaultClient)

			_, isKeyed := keyed[providers.ProviderTrustedRouter]
			assert.Equal(t, tc.keyed, isKeyed)
			assert.Contains(t, clients, providers.ProviderTrustedRouter, "BYOK keys dispatch either way")
		})
	}
}
