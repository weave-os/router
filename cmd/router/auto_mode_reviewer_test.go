package main

import (
	"testing"

	"github.com/stretchr/testify/assert"

	"weave-os/router/internal/providers"
	"weave-os/router/internal/router/policy"
)

func TestEnableFireworksPurposes(t *testing.T) {
	fireworks := map[string]struct{}{providers.ProviderFireworks: {}}
	for _, tc := range []struct {
		name                string
		escalationJudge     bool
		key                 string
		available           map[string]struct{}
		reviewEnv           string
		wantReview          bool
		wantReviewer        bool
		wantOptionalPurpose map[policy.Purpose]bool
	}{
		{name: "no key", available: fireworks},
		{name: "key without provider", key: "k", available: map[string]struct{}{}},
		{name: "reviewer only", key: "k", available: fireworks, wantReviewer: true, wantOptionalPurpose: map[policy.Purpose]bool{policy.PurposeAutoModeReview: true}},
		{name: "judge and review on", escalationJudge: true, key: "k", available: fireworks, reviewEnv: "true", wantReview: true, wantReviewer: true, wantOptionalPurpose: map[policy.Purpose]bool{policy.PurposeEscalationJudge: true, policy.PurposeAutoModeReview: true}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Setenv("ROUTER_AUTO_MODE_REVIEW", tc.reviewEnv)
			var deployment policy.DeploymentPolicyConfig
			review, reviewer := enableFireworksPurposes(&deployment, tc.escalationJudge, tc.key, tc.available)
			assert.Equal(t, tc.wantReview, review)
			assert.Equal(t, tc.wantReviewer, reviewer)
			assert.Equal(t, tc.wantOptionalPurpose, deployment.EnabledOptionalPurposes)
		})
	}
}

func TestEnableFireworksPurposesRejectsMissingKey(t *testing.T) {
	var deployment policy.DeploymentPolicyConfig
	t.Setenv("ROUTER_AUTO_MODE_REVIEW", "")
	assert.Panics(t, func() { enableFireworksPurposes(&deployment, true, "", nil) })
	t.Setenv("ROUTER_AUTO_MODE_REVIEW", "true")
	assert.Panics(t, func() {
		enableFireworksPurposes(&deployment, false, "", map[string]struct{}{providers.ProviderFireworks: {}})
	})
}

func TestNewAutoModeReviewerIsNilWhenDisabled(t *testing.T) {
	assert.Nil(t, newAutoModeReviewer(false, nil, nil, ""))
	assert.Panics(t, func() { newAutoModeReviewer(true, nil, nil, "k") })
}
