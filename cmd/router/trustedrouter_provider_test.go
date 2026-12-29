package main

import (
	"io"
	"log/slog"
	"net/http"
	"testing"

	"github.com/stretchr/testify/assert"

	"weave-os/router/internal/providers"
)

func TestRegisterOpenAICompatProviders_GatesTrustedRouterPlatformKey(t *testing.T) {
	t.Setenv("TRUSTEDROUTER_API_KEY", "sk-tr-test")

	for name, tc := range map[string]struct {
		byokOnly, platformEnabled, keyed bool
	}{
		"platform source":     {platformEnabled: true, keyed: true},
		"managed deployment":  {},
		"BYOK-only overrides": {byokOnly: true, platformEnabled: true},
	} {
		t.Run(name, func(t *testing.T) {
			clients := map[string]providers.Client{}
			keyed := map[string]struct{}{}

			registerOpenAICompatProviders(clients, keyed, slog.New(slog.NewTextHandler(io.Discard, nil)),
				tc.byokOnly, tc.platformEnabled, http.DefaultClient)

			_, isKeyed := keyed[providers.ProviderTrustedRouter]
			assert.Equal(t, tc.keyed, isKeyed)
			assert.Contains(t, clients, providers.ProviderTrustedRouter, "BYOK keys dispatch either way")
		})
	}
}
