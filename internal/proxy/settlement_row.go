package proxy

import (
	"context"
	"time"

	"weave-os/router/internal/auth"
	"weave-os/router/internal/credentials"
	"weave-os/router/internal/requestcontext"
	"weave-os/router/internal/router"
	"weave-os/router/internal/router/catalog"
	"weave-os/router/internal/telemetry"
	"weave-os/router/internal/telemetry/turnrecord"
	"weave-os/router/internal/translate"
)

type settlementRowFacts struct {
	installationID       string
	requestID            string
	requestStart         time.Time
	requestedModel       string
	decision             router.Decision
	decisionProvider     string
	contextSnapshot      []byte
	stickyHit            bool
	pinTier              string
	pinAgeSec            int64
	embedInput           string
	estimatedInputTokens int32
	usage                settlementTurnUsage
	reqPricing           catalog.Pricing
	actPricing           catalog.Pricing
	routeMs              int64
	upstreamLatencyMs    int64
	crossFormat          bool
	statusErr            error
	obs                  observationContext
	captureMode          string
	extractor            *telemetry.UsageExtractor
	includeCache1h       bool
	includeSpeedGeo      bool
	includeLimitHeaders  bool
	includeFinishReasons bool
	includeToolBlocks    bool
	includeClassifier    bool
	respSummary          translate.ResponseSummary
	nativeRespSummary    bool
	lastToolUseName      string
	lastToolUseInput     *int32
	toolErrorCounts      []byte
	autonomyAppendFired  *bool
	workspaceAppendFired *bool
	failoverUsed         *bool
	failoverAttempted    *bool
	sessionKey           []byte
	role                 string
	turnType             string
	toolResultBytes      *int32
	userPrompt           *bool
	errorClass           turnrecord.TurnErrorClass
	failureOwner         turnrecord.FailureOwner
	latestToolCallCounts []byte
	deviceID             string
	clientSessionID      string
	clientApp            string
	credentialKeyPrefix  string
	credentialKeySuffix  string
	credentialSource     string
}

func settlementTelemetryRow(ctx context.Context, s *Service, f settlementRowFacts) turnrecord.InsertTelemetryParams {
	row := turnrecord.InsertTelemetryParams{
		InstallationID:         f.installationID,
		APIKeyID:               requestcontext.APIKeyIDFromContext(ctx),
		RequestID:              f.requestID,
		SpanType:               "router.upstream",
		TraceID:                f.requestID,
		Timestamp:              f.requestStart,
		RequestedModel:         f.requestedModel,
		DecisionModel:          f.decision.Model,
		DecisionProvider:       f.decisionProvider,
		DecisionReason:         telemetryDecisionReason(ctx, f.decision.Reason),
		RequestedAllowedModels: requestedAllowedModelsForTelemetry(ctx),
		EstimatedInputTokens:   f.estimatedInputTokens,
		ContextSnapshot:        f.contextSnapshot,
		StickyHit:              f.stickyHit,
		PinTier:                f.pinTier,
		EmbedInput:             f.embedInput,
		InputTokens:            int32(f.usage.in),
		OutputTokens:           int32(f.usage.out),
		RequestedInputCostUSD:  f.usage.requestedInputCost,
		RequestedOutputCostUSD: catalog.EffectiveOutputCost(catalog.PromptTokens(f.usage.in, f.usage.cacheCreation, f.usage.cacheRead, f.decisionProvider), f.usage.out, f.reqPricing, f.usage.usageMods),
		ActualInputCostUSD:     catalog.EffectiveInputCost(f.usage.in, f.usage.cacheCreation, f.usage.cacheRead, f.actPricing, f.decisionProvider, f.usage.usageMods),
		ActualOutputCostUSD:    catalog.EffectiveOutputCost(catalog.PromptTokens(f.usage.in, f.usage.cacheCreation, f.usage.cacheRead, f.decisionProvider), f.usage.out, f.actPricing, f.usage.usageMods),
		RouteLatencyMs:         f.routeMs,
		UpstreamLatencyMs:      f.upstreamLatencyMs,
		TotalLatencyMs:         s.clock.Now().Sub(f.requestStart).Milliseconds(),
		CrossFormat:            f.crossFormat,
		UpstreamStatusCode:     int32(upstreamStatus(f.statusErr)),
		CandidateModels:        f.obs.CandidateModels,
		ChosenScore:            f.obs.ChosenScore,
		CandidateScores:        f.obs.CandidateScores,
		Propensity:             f.obs.Propensity,
		Strategy:               f.obs.Strategy,
		RouteID:                f.obs.RouteID,
		PolicyRouteKey:         f.obs.PolicyRouteKey,
		PolicyArtifactID:       f.obs.PolicyArtifactID,
		PolicyArtifactSHA256:   f.obs.PolicyArtifactSHA256,
		RosterVersion:          f.obs.RosterVersion,
		SidecarSchemaVersion:   f.obs.SidecarSchemaVersion,
		TrainingAllowed:        f.obs.TrainingAllowed,
		CaptureMode:            f.captureMode,
		DebugRef:               f.obs.DebugRef,
		TTFTMs:                 f.obs.TTFTMs,
		CacheCreationTokens:    cacheTokenPtr(f.usage.cacheCreation),
		CacheReadTokens:        cacheTokenPtr(f.usage.cacheRead),
		ReasoningTokens:        cacheTokenPtr(f.extractor.ReasoningTokens()),
		DeviceID:               f.deviceID,
		SessionID:              f.clientSessionID,
		RouterUserID:           auth.UserIDFrom(ctx),
		ClientApp:              f.clientApp,
		TurnType:               f.turnType,
		RolloutID:              f.obs.RolloutID,
		FailoverUsed:           f.failoverUsed,
		FailoverAttempted:      f.failoverAttempted,
		LastToolUseName:        f.lastToolUseName,
		LastToolUseInputBytes:  f.lastToolUseInput,
		ToolErrorCounts:        f.toolErrorCounts,
		AutonomyAppendFired:    f.autonomyAppendFired,
		WorkspaceAppendFired:   f.workspaceAppendFired,
		SessionKey:             f.sessionKey,
		Role:                   f.role,
		FreshDecisionModel:     f.obs.FreshDecisionModel,
		FreshCandidateScores:   f.obs.FreshCandidateScores,
		PinAgeSec:              int64PtrIf(f.stickyHit && f.pinAgeSec > 0, f.pinAgeSec),
		ToolResultBytes:        f.toolResultBytes,
		UserPrompt:             f.userPrompt,
		ErrorClass:             f.errorClass,
		FailureOwner:           f.failureOwner,
		LatestToolCallCounts:   f.latestToolCallCounts,
		CredentialKeyPrefix:    f.credentialKeyPrefix,
		CredentialKeySuffix:    f.credentialKeySuffix,
		CredentialSource:       f.credentialSource,
	}
	applySettlementSurfaceFields(ctx, &row, f)
	return row
}

func applySettlementSurfaceFields(ctx context.Context, row *turnrecord.InsertTelemetryParams, f settlementRowFacts) {
	if f.includeCache1h {
		row.CacheCreation1hTokens = cacheCreation1hPtr(f.usage.cacheCreation, f.usage.usageMods.CacheCreation1h)
	}
	if f.includeSpeedGeo {
		row.Speed = string(f.extractor.Speed())
		row.InferenceGeo = string(f.extractor.InferenceGeo())
	}
	if f.includeFinishReasons {
		row.UpstreamFinishReason = stringPtrOrEmpty(f.respSummary.UpstreamFinishReason)
		row.StopReason = stringPtrOrEmpty(f.respSummary.StopReason)
	}
	if f.includeToolBlocks {
		row.ToolUseBlocks = int32PtrIfKnown(int32(f.respSummary.ToolUseBlocks), f.respSummary.StopReason != "")
		row.InvalidToolArgsBlocks = int32PtrIfKnown(int32(f.respSummary.InvalidToolArgsBlocks), f.respSummary.StopReason != "" && !f.nativeRespSummary)
	}
	if f.includeClassifier {
		row.ClassifierArtifactID = f.obs.ClassifierArtifactID
		row.ClassifierArtifactSHA256 = f.obs.ClassifierArtifactSHA256
		row.ClassifierPredictedLabel = f.obs.ClassifierPredictedLabel
		row.ClassifierClassOrder = f.obs.ClassifierClassOrder
		row.ClassifierProbabilities = f.obs.ClassifierProbabilities
		row.SelectionPolicyReleaseID = f.obs.SelectionPolicyReleaseID
		row.SelectionPolicySHA256 = f.obs.SelectionPolicySHA256
		row.SelectionHeadGeneration = int64PtrIf(f.obs.SelectionHeadGeneration > 0, f.obs.SelectionHeadGeneration)
		row.SelectionTrace = f.obs.SelectionTrace
	}
	if f.includeLimitHeaders {
		row.UnifiedLimitHeaders = credentials.UnifiedLimitHeadersJSON(ctx)
		row.CodexLimitHeaders = credentials.CodexLimitHeadersJSON(ctx)
	}
}
