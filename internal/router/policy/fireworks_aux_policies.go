package policy

import "weave-os/router/internal/providers"

const AutoModeReviewModel = "deepseek/deepseek-v4.1-flash"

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
		FixedProvider:      providers.ProviderFireworks,
		DispatchClass:      DispatchClassAuxiliaryInference,
		PolicyID:           "aux-auto-mode-review",
		PolicyRevision:     "1",
		Owner:              inferencePolicyOwner,
		Rationale:          "Answer Claude Code's server-side auto-mode review on turns a non-Claude model served, through Fireworks; a failure marks the turn's tool uses unavailable so the client denies them, and inference is funded by Weave.",
		SelectionStrategy:  SelectionStrategyFixedCatalog,
		CandidateSource:    CandidateSourceFixedCatalog,
		FixedCatalogModels: []string{AutoModeReviewModel},
		HardConstraints:    append([]Constraint(nil), fixedConstraints...),
		OverridePrecedence: []OverrideSource{OverrideSourcePolicyDefault},
		Budget:             BudgetSpec{Source: BudgetSourcePolicy, MaxAttempts: 1, TimeoutMillis: 10_000, MaxOutputTokens: 2048},
		Fallback:           FallbackSpec{Kind: FallbackKindNone},
		MigrationStatus:    MigrationStatusExecutor,
	}
}
