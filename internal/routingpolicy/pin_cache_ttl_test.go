package routingpolicy_test

import (
	"testing"
	"time"

	"github.com/stretchr/testify/assert"

	"weave-os/router/internal/providers"
	"weave-os/router/internal/router/sessionpin"
	"weave-os/router/internal/routingpolicy"
)

func TestCacheWarmUsesTheLifetimeOfTheModelThatServedTheLastTurn(t *testing.T) {
	now := time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC)
	for _, tc := range []struct {
		name       string
		pinModel   string
		lastServed string
		gap        time.Duration
		want       bool
	}{
		{name: "GPT-5.6+ served the last turn", pinModel: "gpt-5.5", lastServed: "gpt-6.2-sol", gap: 10 * time.Minute, want: true},
		{name: "Astra after ten minutes", pinModel: "gpt-5.5", lastServed: "gpt-6.3-astra", gap: 10 * time.Minute, want: true},
		{name: "Astra at the minimum lifetime", pinModel: "gpt-6.3-astra", gap: 30 * time.Minute, want: false},
		{name: "pre-5.6 model served the last turn", pinModel: "gpt-6.2-sol", lastServed: "gpt-5.5", gap: 10 * time.Minute, want: false},
		{name: "effort suffix on the served model", pinModel: "gpt-5.5", lastServed: "gpt-6.2-sol:high", gap: 10 * time.Minute, want: true},
		{name: "no served model recorded falls back to the pin", pinModel: "gpt-6.2-sol", gap: 10 * time.Minute, want: true},
		{name: "past the 30-minute minimum", pinModel: "gpt-6.2-sol", lastServed: "gpt-6.2-sol", gap: 31 * time.Minute, want: false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			pin := sessionpin.Pin{
				Provider:        providers.ProviderOpenAI,
				Model:           tc.pinModel,
				LastServedModel: tc.lastServed,
				LastTurnEndedAt: now.Add(-tc.gap),
			}
			assert.Equal(t, tc.want, routingpolicy.CacheWarm(pin, now))
		})
	}
}
