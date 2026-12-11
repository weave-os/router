package main

import (
	"weave-os/router/internal/config"
	"weave-os/router/internal/router/hmm"
)

const (
	envHMMUpgradeConfidenceThreshold = "ROUTER_HMM_UPGRADE_CONFIDENCE_THRESHOLD"
	envHMMDowngradeGate              = "ROUTER_HMM_DOWNGRADE_GATE"
	envHMMDowngradeHysteresisTurns   = "ROUTER_HMM_DOWNGRADE_HYSTERESIS_TURNS"
)

func hmmConfigFromEnv() (hmm.Config, error) {
	cfg := hmm.DefaultConfig()
	threshold := parseEnvFloat(envHMMUpgradeConfidenceThreshold, cfg.UpgradeConfidenceThreshold)
	if threshold >= 0 && threshold <= 1 {
		cfg.UpgradeConfidenceThreshold = threshold
	}
	cfg.DowngradeGate = config.GetOr(envHMMDowngradeGate, boolDefault(cfg.DowngradeGate)) == "true"
	cfg.DowngradeHysteresisTurns = parseEnvNonNegativeInt(envHMMDowngradeHysteresisTurns, cfg.DowngradeHysteresisTurns)
	return cfg, nil
}
