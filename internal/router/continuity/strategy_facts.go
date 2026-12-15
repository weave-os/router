package continuity

import (
	"time"

	"weave-os/router/internal/router"
	"weave-os/router/internal/router/planner"
	"weave-os/router/internal/router/sessionpin"
)

type AuthoritativeHold int

const (
	AuthoritativeServe AuthoritativeHold = iota
	AuthoritativeHoldUpgradeConfidenceLow
	AuthoritativeHoldDowngradeConfidenceLow
	AuthoritativeHoldDowngradeHysteresis
)

type AuthoritativeGuards struct {
	ConfidenceThreshold float64
	UpgradeGate         bool
	DowngradeGate       bool
	HysteresisTurns     int
}

type AuthoritativeVerdict struct {
	Hold            AuthoritativeHold
	Threshold       float64
	Confidence      float64
	Downgrade       bool
	DowngradeVotes  int
	HysteresisTurns int
}

type CostGateConfig struct {
	AvailableModels            map[string]struct{}
	RegisteredProviders        func() map[string]struct{}
	UpgradeConfidenceThreshold float64
	DowngradeGate              bool
	DowngradeHysteresisTurns   int
}

type CostGateInput struct {
	Request              router.Request
	ActivePin            sessionpin.Pin
	HMMHistory           sessionpin.Pin
	Fresh                router.Decision
	EstimatedInputTokens int
	PrefixBroken         bool
	Planner              planner.EVConfig
	Now                  time.Time
}

const DefaultUpgradeConfidenceThreshold = 0.50

const DefaultDowngradeHysteresisTurns = 2

type AuthoritativeConfig struct {
	UpgradeConfidenceThreshold float64
	DowngradeGate              bool
	DowngradeHysteresisTurns   int
}

func DefaultAuthoritativeConfig() AuthoritativeConfig {
	return AuthoritativeConfig{
		UpgradeConfidenceThreshold: DefaultUpgradeConfidenceThreshold,
		DowngradeGate:              true,
		DowngradeHysteresisTurns:   DefaultDowngradeHysteresisTurns,
	}
}

type PinState struct {
	PolicyGroup  string
	UpgradeVotes int
}

type ClassifierTelemetry struct {
	Margin         *float64
	PolicyGroup    string
	ArtifactID     string
	ArtifactSHA256 string
	PredictedLabel string
	ClassOrder     []string
	Probabilities  map[string]float64
	SelectionTrace *router.SelectionTrace
}
