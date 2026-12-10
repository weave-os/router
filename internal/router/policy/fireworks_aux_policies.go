package policy

import "weave-os/router/internal/providers"

const (
	AutoModeReviewModel       = "deepseek/deepseek-v4.1-flash"
	AutoModeReviewClaudeModel = "claude-haiku-5-5"
)

func escalationJudgePolicy(fixedConstraints []Constraint) PolicySpec {
	return PolicySpec{
		Purpose:            PurposeEscalationJudge,
		Optional:           true,
		FixedProvider:      providers.ProviderFireworks,
		DispatchClass:      DispatchClassAuxiliaryInference,
		PolicyID:           "aux-escalation-judge",
		PolicyRevision:     "2",
		Owner:              inferencePolicyOwner,
		Rationale:          "Judge a completed conversation prefix asynchronously with the pinned Switchyard rubric through Fireworks; failures leave serving unchanged and inference is funded by Weave.",
		SelectionStrategy:  SelectionStrategyFixedCatalog,
		CandidateSource:    CandidateSourceFixedCatalog,
		FixedCatalogModels: []string{EscalationJudgeModel},
		HardConstraints:    append([]Constraint(nil), fixedConstraints...),
		OverridePrecedence: []OverrideSource{OverrideSourcePolicyDefault},
		Budget:             BudgetSpec{Source: BudgetSourcePolicy, MaxAttempts: 1, TimeoutMillis: 20_000, MaxOutputTokens: 4096},
		Fallback:           FallbackSpec{Kind: FallbackKindNone},
		MigrationStatus:    MigrationStatusExecutor,
	}
}

func autoModeReviewPolicy(fixedConstraints []Constraint) PolicySpec {
	return PolicySpec{
		Purpose:            PurposeAutoModeReview,
		Optional:           true,
		DispatchClass:      DispatchClassAuxiliaryInference,
		PolicyID:           "aux-auto-mode-review",
		PolicyRevision:     "1",
		Owner:              inferencePolicyOwner,
		Rationale:          "Answer Claude Code's server-side auto-mode review on turns served by a non-Claude model: through Weave-funded Fireworks when the installation allows Fireworks, else with Claude on the customer's own Anthropic credential; a failure marks the turn's tool uses unavailable so the client denies them.",
		SelectionStrategy:  SelectionStrategyFixedCatalog,
		CandidateSource:    CandidateSourceFixedCatalog,
		FixedCatalogModels: []string{AutoModeReviewModel, AutoModeReviewClaudeModel},
		HardConstraints:    append([]Constraint(nil), fixedConstraints...),
		OverridePrecedence: []OverrideSource{OverrideSourcePolicyDefault},
		Budget:             BudgetSpec{Source: BudgetSourcePolicy, MaxAttempts: 1, TimeoutMillis: 10_000, MaxOutputTokens: 2048},
		Fallback:           FallbackSpec{Kind: FallbackKindNone},
		MigrationStatus:    MigrationStatusExecutor,
	}
}
