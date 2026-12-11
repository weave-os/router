package main

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"weave-os/router/internal/router/hmm"
)

func TestHMMConfigFromEnvDefaults(t *testing.T) {
	cfg, err := hmmConfigFromEnv()
	require.NoError(t, err)
	assert.Equal(t, hmm.DefaultConfig(), cfg)
}

func TestHMMConfigFromEnvMapsEveryField(t *testing.T) {
	for key, value := range map[string]string{
		envHMMUpgradeConfidenceThreshold: "0.2",
		envHMMDowngradeGate:              "false",
		envHMMDowngradeHysteresisTurns:   "3",
	} {
		t.Setenv(key, value)
	}
	cfg, err := hmmConfigFromEnv()
	require.NoError(t, err)
	assert.Equal(t, hmm.Config{
		UpgradeConfidenceThreshold: 0.2,
		DowngradeGate:              false,
		DowngradeHysteresisTurns:   3,
	}, cfg)
}

func TestHMMConfigFromEnvKeepsThresholdDefaultOutsideUnitInterval(t *testing.T) {
	for _, raw := range []string{"-0.1", "1.5", "x"} {
		t.Setenv(envHMMUpgradeConfidenceThreshold, raw)
		cfg, err := hmmConfigFromEnv()
		require.NoError(t, err)
		assert.InDelta(t, hmm.DefaultUpgradeConfidenceThreshold, cfg.UpgradeConfidenceThreshold, 1e-9, raw)
	}
	t.Setenv(envHMMUpgradeConfidenceThreshold, "0")
	cfg, err := hmmConfigFromEnv()
	require.NoError(t, err)
	assert.InDelta(t, 0.0, cfg.UpgradeConfidenceThreshold, 1e-9)
}
