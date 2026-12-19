package main

import (
	"io"
	"log/slog"
	"net/http"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"weave-os/router/internal/providers"
)

func TestRegisterNodecodeProvider(t *testing.T) {
	logger := slog.New(slog.NewTextHandler(io.Discard, nil))

	t.Run("deployment key enables provider", func(t *testing.T) {
		t.Setenv("NODECODE_API_KEY", "sk-nc-test")
		t.Setenv("NODECODE_BASE_URL", "")
		providerMap := map[string]providers.Client{}
		envKeyed := map[string]struct{}{}

		registerNodecodeProvider(providerMap, envKeyed, logger, false, http.DefaultClient)

		require.Contains(t, providerMap, providers.ProviderNodecode)
		_, ok := envKeyed[providers.ProviderNodecode]
		assert.True(t, ok)
	})

	t.Run("byokOnly ignores env key", func(t *testing.T) {
		t.Setenv("NODECODE_API_KEY", "sk-nc-test")
		providerMap := map[string]providers.Client{}
		envKeyed := map[string]struct{}{}

		registerNodecodeProvider(providerMap, envKeyed, logger, true, http.DefaultClient)

		require.Contains(t, providerMap, providers.ProviderNodecode)
		_, ok := envKeyed[providers.ProviderNodecode]
		assert.False(t, ok)
	})
}
