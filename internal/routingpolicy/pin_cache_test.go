package routingpolicy_test

import (
	"testing"
	"time"

	"github.com/stretchr/testify/assert"

	"weave-os/router/internal/providers"
	"weave-os/router/internal/routingpolicy"
	"weave-os/router/internal/router/candidates"
	"weave-os/router/internal/router/catalog"
	"weave-os/router/internal/router/sessionpin"
)

func TestBaseModelOfStripsEffort(t *testing.T) {
	gpt := string(catalog.ModelIDGPT55)
	assert.Equal(t, gpt, candidates.BaseModelOf(gpt+":high"))
	assert.Equal(t, string(catalog.ModelIDClaudeHaiku45), candidates.BaseModelOf(string(catalog.ModelIDClaudeHaiku45)))
}

func TestPinCacheColdPrefersRecordedWriteTTLOverProviderDefault(t *testing.T) {
	now := time.Now()
	const model = "claude-opus-4-5"

	anthropicPinIdle20m := func(writeTTLSeconds int, servedModel string) sessionpin.Pin {
		return sessionpin.Pin{
			Provider:        providers.ProviderAnthropic,
			Model:           servedModel,
			LastTurnEndedAt: now.Add(-20 * time.Minute),
			ModelCaches: sessionpin.ModelCaches{
				sessionpin.BaseModelOf(servedModel): {
					ServedAt:        now.Add(-20 * time.Minute),
					WriteTTLSeconds: writeTTLSeconds,
				},
			},
		}
	}

	t.Run("recorded_5m_ephemeral_ttl_reads_cold_at_20m_despite_1h_anthropic_default", func(t *testing.T) {
		assert.True(t, routingpolicy.PinCacheCold(anthropicPinIdle20m(300, model), false, now))
	})

	t.Run("recorded_1h_ttl_stays_warm_at_20m", func(t *testing.T) {
		assert.False(t, routingpolicy.PinCacheCold(anthropicPinIdle20m(3600, model), false, now))
	})

	t.Run("effort_suffixed_model_resolves_to_base_model_cache_entry", func(t *testing.T) {
		assert.True(t, routingpolicy.PinCacheCold(anthropicPinIdle20m(300, model+":high"), false, now))
	})

	t.Run("no_recorded_ttl_falls_back_to_1h_anthropic_provider_default", func(t *testing.T) {
		assert.False(t, routingpolicy.PinCacheCold(sessionpin.Pin{
			Provider:        providers.ProviderAnthropic,
			Model:           model,
			LastTurnEndedAt: now.Add(-20 * time.Minute),
		}, false, now))
	})
}
