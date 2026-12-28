package policy_test

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"weave-os/router/internal/providers"
	"weave-os/router/internal/router"
	"weave-os/router/internal/router/policy"
)

func TestEscalationJudgePolicyOnlyResolvesFireworks(t *testing.T) {
	resolver := newPlanResolver(t, modelSet(policy.EscalationJudgeModel), providerSet(providers.ProviderDeepInfra, providers.ProviderFireworks))
	plan, err := resolver.Resolve(policy.ResolutionRequest{Purpose: policy.PurposeEscalationJudge})
	require.NoError(t, err)
	assert.Equal(t, providers.ProviderFireworks, plan.SelectedTarget().Provider)
	assert.Equal(t, "accounts/fireworks/models/glm-5p3-flash", plan.SelectedTarget().UpstreamID)
	assert.Empty(t, plan.AlternativeTargets())
	assert.Equal(t, 1, plan.Budget().MaxAttempts)
	assert.EqualValues(t, 20_000, plan.Budget().TimeoutMillis)
	resolver = newPlanResolver(t, modelSet(policy.EscalationJudgeModel), providerSet(providers.ProviderDeepInfra))
	_, err = resolver.Resolve(policy.ResolutionRequest{Purpose: policy.PurposeEscalationJudge, RouterRequest: router.Request{EnabledProviders: providerSet(providers.ProviderDeepInfra)}})
	require.Error(t, err)
}

func TestEscalationJudgeDeploymentIsOptional(t *testing.T) {
	config := policy.DeploymentPolicyConfig{AvailableProviders: providerSet(providers.ProviderAnthropic), TargetOverrides: []policy.PurposeTargetOverride{}}
	for _, purpose := range []policy.Purpose{policy.PurposeTitleGeneration, policy.PurposeClassifier, policy.PurposeProbe, policy.PurposeSubAgentDispatch, policy.PurposeClientCompaction} {
		config.TargetOverrides = append(config.TargetOverrides, policy.PurposeTargetOverride{Purpose: purpose, Target: policy.TargetOverride{Source: policy.OverrideSourceDeployment, CatalogID: policy.UtilityHardPinDefaultModel, Provider: providers.ProviderAnthropic}})
	}
	require.NoError(t, policy.DefaultRegistry().ValidateDeployment(config))
	config.EnabledOptionalPurposes = map[policy.Purpose]bool{policy.PurposeEscalationJudge: true}
	require.Error(t, policy.DefaultRegistry().ValidateDeployment(config))
	config.AvailableProviders[providers.ProviderFireworks] = struct{}{}
	require.NoError(t, policy.DefaultRegistry().ValidateDeployment(config))
}
