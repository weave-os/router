package candidates_test

import (
	"testing"

	"github.com/stretchr/testify/assert"

	"weave-os/router/internal/providers"
	"weave-os/router/internal/router"
	"weave-os/router/internal/router/candidates"
	"weave-os/router/internal/router/catalog"
	"weave-os/router/internal/router/sessionpin"
	"weave-os/router/internal/subscriptions/entitlement"
)

func TestExcludeMaxedModelCopiesBothExclusionSets(t *testing.T) {
	excluded := map[string]struct{}{outputLimitSecondModel: {}}
	safety := map[string]struct{}{}
	req := router.Request{Candidates: router.Candidates{ExcludedModels: excluded, SafetyExcludedModels: safety}}

	got := candidates.ExcludeMaxedModel(req, outputLimitFirstModel)

	assert.Equal(t, map[string]struct{}{outputLimitFirstModel: {}, outputLimitSecondModel: {}}, got.Candidates.ExcludedModels)
	assert.Equal(t, map[string]struct{}{outputLimitFirstModel: {}}, got.Candidates.SafetyExcludedModels)
	assert.Equal(t, map[string]struct{}{outputLimitSecondModel: {}}, excluded)
	assert.Empty(t, safety)
}

func TestReadmitPinnedModelKeepsOtherExclusionsAndDoesNotMutateCallerMaps(t *testing.T) {
	excluded := map[string]struct{}{outputLimitFirstModel: {}, outputLimitSecondModel: {}}
	safety := map[string]struct{}{outputLimitFirstModel: {}, outputLimitSecondModel: {}}
	contextWindow := map[string]struct{}{outputLimitFirstModel: {}, outputLimitSecondModel: {}}
	req := router.Request{Candidates: router.Candidates{
		ExcludedModels:              excluded,
		SafetyExcludedModels:        safety,
		ContextWindowExcludedModels: contextWindow,
	}}

	got := candidates.ReadmitPinnedModel(req, outputLimitFirstModel)

	assert.Equal(t, map[string]struct{}{outputLimitSecondModel: {}}, got.Candidates.ExcludedModels)
	assert.Equal(t, map[string]struct{}{outputLimitSecondModel: {}}, got.Candidates.SafetyExcludedModels)
	assert.Equal(t, map[string]struct{}{outputLimitFirstModel: {}, outputLimitSecondModel: {}}, got.Candidates.ContextWindowExcludedModels)
	assert.Contains(t, excluded, outputLimitFirstModel, "caller ExcludedModels map must not be mutated")
	assert.Contains(t, safety, outputLimitFirstModel, "caller SafetyExcludedModels map must not be mutated")
	assert.Contains(t, contextWindow, outputLimitFirstModel, "caller ContextWindowExcludedModels map must not be mutated")
}

func TestAutomaticPinEligible_EnforcesAllowlistProductAndDatedExclusions(t *testing.T) {
	t.Run("rejects_pin_outside_allowlist_even_when_absent_from_excluded_models", func(t *testing.T) {
		pin := sessionpin.Pin{Model: "legacy-off-roster-model", Provider: providers.ProviderAnthropic}
		req := router.Request{Candidates: router.Candidates{AllowedModels: map[string]struct{}{outputLimitSecondModel: {}}}}
		assert.False(t, candidates.AutomaticPinEligible(pin, req))
	})

	t.Run("rejects_dated_pin_against_exact_canonical_allowlist", func(t *testing.T) {
		pin := sessionpin.Pin{Model: "claude-sonnet-4-5-20250929", Provider: providers.ProviderAnthropic}
		req := router.Request{Candidates: router.Candidates{AllowedModels: map[string]struct{}{"claude-sonnet-4-5": {}}}}
		assert.False(t, candidates.AutomaticPinEligible(pin, req))
	})

	t.Run("accepts_pin_present_in_allowlist", func(t *testing.T) {
		pin := sessionpin.Pin{Model: outputLimitSecondModel, Provider: providers.ProviderAnthropic}
		req := router.Request{Candidates: router.Candidates{AllowedModels: map[string]struct{}{outputLimitSecondModel: {}}}}
		assert.True(t, candidates.AutomaticPinEligible(pin, req))
	})

	t.Run("rejects_date_qualified_pin_when_canonical_id_is_excluded", func(t *testing.T) {
		pin := sessionpin.Pin{Model: "claude-sonnet-4-5-20250929", Provider: providers.ProviderAnthropic}
		req := router.Request{Candidates: router.Candidates{ExcludedModels: map[string]struct{}{"claude-sonnet-4-5": {}}}}
		assert.False(t, candidates.AutomaticPinEligible(pin, req))
	})

	t.Run("rejects_date_qualified_closed_source_pin_under_open_source_boundary", func(t *testing.T) {
		pin := sessionpin.Pin{Model: "claude-sonnet-4-5-20250929", Provider: providers.ProviderAnthropic}
		req := router.Request{ProductEligibility: entitlement.ModelBoundaryFor(entitlement.PlanMax)}
		assert.False(t, candidates.AutomaticPinEligible(pin, req))
	})

	t.Run("accepts_open_source_pin_under_open_source_boundary", func(t *testing.T) {
		pin := sessionpin.Pin{Model: catalog.ModelMiMoV26Flash, Provider: providers.ProviderOpenRouter}
		req := router.Request{ProductEligibility: entitlement.ModelBoundaryFor(entitlement.PlanMax)}
		assert.True(t, candidates.AutomaticPinEligible(pin, req))
	})
}

func TestPolicyDeadlineDefault_EnforcesAllowlistProductAndImageEligibility(t *testing.T) {
	served := []string{providers.ProviderAnthropic, providers.ProviderOpenRouter, providers.ProviderFireworks}

	_, ok := candidates.PolicyDeadlineDefault("claude-sonnet-4-5", router.Request{
		Candidates: router.Candidates{AllowedModels: map[string]struct{}{"claude-haiku-4-5": {}}},
	}, served)
	assert.False(t, ok, "default model outside AllowedModels must not be selected")

	_, ok = candidates.PolicyDeadlineDefault("claude-sonnet-4-5", router.Request{
		ProductEligibility: entitlement.ModelBoundaryFor(entitlement.PlanMax),
	}, served)
	assert.False(t, ok, "closed-source default model must not be selected under PlanMax")

	_, ok = candidates.PolicyDeadlineDefault("deepseek-v3.2", router.Request{
		HasImages: true,
	}, served)
	assert.False(t, ok, "text-only default model must not be selected on image-bearing turn")

	dec, ok := candidates.PolicyDeadlineDefault("claude-haiku-4-5", router.Request{
		Candidates: router.Candidates{AllowedModels: map[string]struct{}{"claude-haiku-4-5": {}}},
	}, served)
	assert.True(t, ok)
	assert.Equal(t, "claude-haiku-4-5", dec.Model)
}
