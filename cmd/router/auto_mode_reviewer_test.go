package main

import (
	"testing"

	"github.com/stretchr/testify/assert"

	"weave-os/router/internal/providers"
	"weave-os/router/internal/router/policy"
)

func TestEnableFireworksPurposes(t *testing.T) {
	fireworks := map[string]struct{}{providers.ProviderFireworks: {}}
	reviewOnly := map[policy.Purpose]bool{policy.PurposeAutoModeReview: true}
	for _, tc := range []struct {
		name                string
		escalationJudge     bool
		key                 string
		deploymentKeyed     map[string]struct{}
		reviewEnv           string
		wantReview          bool
		wantWeaveLane       bool
		wantOptionalPurpose map[policy.Purpose]bool
	}{
		{name: "no key", deploymentKeyed: fireworks, wantOptionalPurpose: reviewOnly},
		{name: "key but fireworks is not deployment-keyed (managed BYOK-only)", key: "k", deploymentKeyed: map[string]struct{}{}, reviewEnv: "true", wantReview: true, wantOptionalPurpose: reviewOnly},
		{name: "weave-funded lane", key: "k", deploymentKeyed: fireworks, wantWeaveLane: true, wantOptionalPurpose: reviewOnly},
		{name: "judge and review on", escalationJudge: true, key: "k", deploymentKeyed: fireworks, reviewEnv: "true", wantReview: true, wantWeaveLane: true, wantOptionalPurpose: map[policy.Purpose]bool{policy.PurposeEscalationJudge: true, policy.PurposeAutoModeReview: true}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Setenv("ROUTER_AUTO_MODE_REVIEW", tc.reviewEnv)
			var deployment policy.DeploymentPolicyConfig
			review, weaveLane := enableFireworksPurposes(&deployment, tc.escalationJudge, tc.key, tc.deploymentKeyed)
			assert.Equal(t, tc.wantReview, review)
			assert.Equal(t, tc.wantWeaveLane, weaveLane)
			assert.Equal(t, tc.wantOptionalPurpose, deployment.EnabledOptionalPurposes)
		})
	}
}

func TestEnableFireworksPurposesRejectsMissingJudgeKey(t *testing.T) {
	var deployment policy.DeploymentPolicyConfig
	assert.Panics(t, func() { enableFireworksPurposes(&deployment, true, "", nil) })
}

func TestNewAutoModeReviewerNeedsItsDependencies(t *testing.T) {
	assert.Panics(t, func() { newAutoModeReviewer(nil, nil, true, "k") })
}
