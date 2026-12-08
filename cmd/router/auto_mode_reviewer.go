package main

import (
	"weave-os/router/internal/autoreview"
	"weave-os/router/internal/autoreviewer"
	"weave-os/router/internal/config"
	"weave-os/router/internal/dispatch"
	"weave-os/router/internal/providers"
	openaiCompatProvider "weave-os/router/internal/providers/openaicompat"
	"weave-os/router/internal/router/policy"
)

func enableFireworksPurposes(deployment *policy.DeploymentPolicyConfig, escalationJudgeEnabled bool, fireworksKey string, deploymentKeyedProviders map[string]struct{}) (autoModeReviewDefault, weaveFundedReviewLane bool) {
	if escalationJudgeEnabled && fireworksKey == "" {
		panic("FIREWORKS_API_KEY is required when the escalation judge is enabled")
	}
	enabled := map[policy.Purpose]bool{policy.PurposeAutoModeReview: true}
	if escalationJudgeEnabled {
		enabled[policy.PurposeEscalationJudge] = true
	}
	_, fireworksDeploymentKeyed := deploymentKeyedProviders[providers.ProviderFireworks]
	weaveFundedReviewLane = fireworksKey != "" && fireworksDeploymentKeyed
	autoModeReviewDefault = config.GetOr("ROUTER_AUTO_MODE_REVIEW", "false") == "true"
	deployment.EnabledOptionalPurposes = enabled
	return autoModeReviewDefault, weaveFundedReviewLane
}

func newAutoModeReviewer(plans *policy.PlanResolver, executor *dispatch.Executor, weaveFundedReviewLane bool, fireworksKey string) autoreview.Reviewer {
	if !weaveFundedReviewLane {
		fireworksKey = ""
	}
	reviewer, err := autoreviewer.New(plans, executor, fireworksKey, config.GetOr("FIREWORKS_BASE_URL", openaiCompatProvider.FireworksBaseURL))
	if err != nil {
		panic(err)
	}
	return reviewer
}
