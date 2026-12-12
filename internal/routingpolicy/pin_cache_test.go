package routingpolicy_test

import (
	"testing"
	"time"

	"github.com/stretchr/testify/assert"

	"weave-os/router/internal/providers"
	"weave-os/router/internal/router/candidates"
	"weave-os/router/internal/router/catalog"
	"weave-os/router/internal/router/sessionpin"
	"weave-os/router/internal/routingpolicy"
)

func TestBaseModelOfStripsEffort(t *testing.T) {
	gpt := string(catalog.ModelIDGPT55)
	assert.Equal(t, gpt, candidates.BaseModelOf(gpt+":high"))
	assert.Equal(t, string(catalog.ModelIDClaudeHaiku45), candidates.BaseModelOf(string(catalog.ModelIDClaudeHaiku45)))
}

func TestPinCacheColdPrefersRecordedWriteTTLOverProviderDefault(t *testing.T) {
	now := time.Now()
	model := string(catalog.ModelIDClaudeOpus48)

	anthropicPinIdle20m := func(writeTTLSeconds int, servedModel string) sessionpin.Pin {
		return sessionpin.Pin{
			Provider:        providers.ProviderAnthropic,
			Model:           servedModel,
			LastServedModel: servedModel,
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

	t.Run("history_style_pin_with_empty_model_keys_off_last_served_model", func(t *testing.T) {
		pin := sessionpin.Pin{
			Provider:        providers.ProviderAnthropic,
			LastServedModel: model,
			LastTurnEndedAt: now.Add(-20 * time.Minute),
			ModelCaches: sessionpin.ModelCaches{
				sessionpin.BaseModelOf(model): {ServedAt: now.Add(-20 * time.Minute), WriteTTLSeconds: 300},
			},
		}
		assert.True(t, routingpolicy.PinCacheCold(pin, false, now))
	})

	t.Run("recorded_ttl_is_capped_at_the_providers_window_outside_anthropic_family", func(t *testing.T) {
		gpt := string(catalog.ModelIDGPT55)
		pin := sessionpin.Pin{
			Provider:        providers.ProviderOpenAI,
			Model:           gpt,
			LastServedModel: gpt,
			LastTurnEndedAt: now.Add(-20 * time.Minute),
			ModelCaches: sessionpin.ModelCaches{
				sessionpin.BaseModelOf(gpt): {ServedAt: now.Add(-20 * time.Minute), WriteTTLSeconds: 3600},
			},
		}
		assert.True(t, routingpolicy.PinCacheCold(pin, false, now))
	})

	t.Run("anthropic_family_gateway_keeps_recorded_ttl_uncapped_despite_short_provider_window", func(t *testing.T) {
		pin := sessionpin.Pin{
			Provider:        providers.ProviderConcentrateAnthropic,
			Model:           model,
			LastServedModel: model,
			LastTurnEndedAt: now.Add(-20 * time.Minute),
			ModelCaches: sessionpin.ModelCaches{
				sessionpin.BaseModelOf(model): {ServedAt: now.Add(-20 * time.Minute), WriteTTLSeconds: 3600},
			},
		}
		assert.False(t, routingpolicy.PinCacheCold(pin, false, now))
	})

	t.Run("zero_recorded_ttl_falls_back_to_provider_default", func(t *testing.T) {
		assert.False(t, routingpolicy.PinCacheCold(anthropicPinIdle20m(0, model), false, now))
	})

	t.Run("no_cache_entry_falls_back_to_1h_anthropic_provider_default", func(t *testing.T) {
		assert.False(t, routingpolicy.PinCacheCold(sessionpin.Pin{
			Provider:        providers.ProviderAnthropic,
			Model:           model,
			LastServedModel: model,
			LastTurnEndedAt: now.Add(-20 * time.Minute),
		}, false, now))
	})
}
