package dispatch

import (
	"time"

	"weave-os/router/internal/router/catalog"
)

// SetHoldMax shortens the early-stop hold so a test can observe the timeout.
func (g *EarlyStopGate) SetHoldMax(d time.Duration) { g.holdMax = d }

const (
	EarlyStopHoldCap = earlyStopHoldCap
	EarlyStopHoldMax = earlyStopHoldMax
)

// UsableForTest applies the cooldown filter to an explicit binding list, so
// tests can use synthetic models that are not in the catalog.
func (h *BindingHealth) UsableForTest(catalogID string, bindings []catalog.ProviderBinding) []catalog.ProviderBinding {
	return h.usable(nil, catalogID, bindings, nil)
}
