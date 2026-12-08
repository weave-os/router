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

func enableFireworksPurposes(deployment *policy.DeploymentPolicyConfig, escalationJudgeEnabled bool, fireworksKey string, availableProviders map[string]struct{}) bool {
	if escalationJudgeEnabled && fireworksKey == "" {
		panic("FIREWORKS_API_KEY is required when the escalation judge is enabled")
	}
	enabled := map[policy.Purpose]bool{}
	if escalationJudgeEnabled {
		enabled[policy.PurposeEscalationJudge] = true
	}
	_, fireworksAvailable := availableProviders[providers.ProviderFireworks]
	autoModeReviewerEnabled := fireworksKey != "" && fireworksAvailable
	if autoModeReviewerEnabled {
		enabled[policy.PurposeAutoModeReview] = true
	}
	if len(enabled) > 0 {
		deployment.EnabledOptionalPurposes = enabled
	}
	return autoModeReviewerEnabled
}

func newAutoModeReviewer(enabled bool, plans *policy.PlanResolver, executor *dispatch.Executor, apiKey string) autoreview.Reviewer {
	if !enabled {
		return nil
	}
	reviewer, err := autoreviewer.New(plans, executor, apiKey, config.GetOr("FIREWORKS_BASE_URL", openaiCompatProvider.FireworksBaseURL))
	if err != nil {
		panic(err)
	}
	return reviewer
}
