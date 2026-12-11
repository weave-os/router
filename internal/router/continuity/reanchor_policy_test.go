package continuity_test

import (
	"testing"

	"github.com/stretchr/testify/assert"

	"weave-os/router/internal/providers"
	"weave-os/router/internal/router"
	"weave-os/router/internal/router/catalog"
	"weave-os/router/internal/router/continuity"
	"weave-os/router/internal/router/sessionpin"
	"weave-os/router/internal/subscriptions/entitlement"
)

func TestJudgeReanchor_EnforcesAllowlistProductAndDatedExclusions(t *testing.T) {
	available := map[string]struct{}{
		"claude-opus-5":              {},
		"claude-sonnet-4-5":          {},
		"claude-sonnet-4-5-20250929": {},
		"claude-haiku-4-5":           {},
		catalog.ModelMiMoV26Flash:    {},
	}
	freshLow := router.Decision{Provider: providers.ProviderAnthropic, Model: "claude-haiku-4-5"}

	t.Run("rejects_expired_higher_tier_pin_outside_allowlist_with_nil_excluded", func(t *testing.T) {
		pin := sessionpin.Pin{Provider: providers.ProviderAnthropic, Model: "claude-opus-5"}
		req := router.Request{
			Candidates: router.Candidates{AllowedModels: map[string]struct{}{"claude-haiku-4-5": {}}},
		}
		assert.Equal(t, continuity.ReanchorNone, continuity.JudgeReanchor(pin, freshLow, req, available))
	})

	t.Run("rejects_expired_date_qualified_pin_when_canonical_id_excluded", func(t *testing.T) {
		pin := sessionpin.Pin{Provider: providers.ProviderAnthropic, Model: "claude-sonnet-4-5-20250929"}
		req := router.Request{
			Candidates: router.Candidates{ExcludedModels: map[string]struct{}{"claude-sonnet-4-5": {}}},
		}
		assert.Equal(t, continuity.ReanchorNone, continuity.JudgeReanchor(pin, freshLow, req, available))
	})

	t.Run("rejects_expired_closed_source_pin_under_open_source_boundary", func(t *testing.T) {
		pin := sessionpin.Pin{Provider: providers.ProviderAnthropic, Model: "claude-opus-5"}
		req := router.Request{ProductEligibility: entitlement.ModelBoundaryFor(entitlement.PlanMax)}
		assert.Equal(t, continuity.ReanchorNone, continuity.JudgeReanchor(pin, freshLow, req, available))
	})

	t.Run("serves_eligible_expired_higher_tier_pin", func(t *testing.T) {
		pin := sessionpin.Pin{Provider: providers.ProviderAnthropic, Model: "claude-opus-5"}
		req := router.Request{
			Candidates: router.Candidates{AllowedModels: map[string]struct{}{"claude-opus-5": {}, "claude-haiku-4-5": {}}},
		}
		assert.Equal(t, continuity.ReanchorServe, continuity.JudgeReanchor(pin, freshLow, req, available))
	})
}
