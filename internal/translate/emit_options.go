package translate

import "weave-os/router/internal/router"

type EmitOptions struct {
	TargetModel string

	TargetProvider     string
	Capabilities       router.ModelSpec
	IncludeStreamUsage bool

	SessionAffinity string

	StripPromptCacheKey bool

	ModelSwitched bool

	StripThinkingHistory bool

	ForceReasoningEffort string

	ForceEffort string

	ClientEffort string

	EnableExtendedContext bool

	EnableServerSideFallback bool

	KeepCrossVendorOrchestrationTools bool

	KeepCrossVendorTaskTools bool

	AppendAutonomySystem bool

	AppendWorkspaceSystem bool

	StripOutputConfigFormat bool

	DowngradeGeminiValidatedToAuto bool

	ReasoningReplayScope string

	FastMode bool

	PlaceholderUnsignedToolSignatures bool
}
