package proxy

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"time"

	"weave-os/router/internal/dispatch"
	"weave-os/router/internal/flags"
	"weave-os/router/internal/inference"
	"weave-os/router/internal/observability"
	"weave-os/router/internal/providers"
	"weave-os/router/internal/requestcontext"
	"weave-os/router/internal/router"
	"weave-os/router/internal/router/candidates"
	"weave-os/router/internal/router/catalog"
	"weave-os/router/internal/router/continuity"
	"weave-os/router/internal/router/escalation"
	"weave-os/router/internal/router/policy"
	"weave-os/router/internal/telemetry/turnrecord"

	"weave-os/router/internal/router/sessionpin"
	"weave-os/router/internal/router/turntype"
	"weave-os/router/internal/routingpolicy"
	"weave-os/router/internal/telemetry"
	"weave-os/router/internal/translate"

	"github.com/google/uuid"
)

func addToSet(set map[string]struct{}, model string) map[string]struct{} {
	out := make(map[string]struct{}, len(set)+1)
	for k := range set {
		out[k] = struct{}{}
	}
	out[model] = struct{}{}
	return out
}

func clearPinEvidence(res *routingpolicy.TurnRoute) {
	res.PinModel = ""
	res.PinProvider = ""
	res.PinPolicyGroup = ""
	res.PinAgeSec = 0
	res.PriorTurnGapMS = nil
}

func plannerInputTokens(env *translate.RequestEnvelope, feats translate.RoutingFeatures) int {
	if env == nil {
		return feats.Tokens
	}
	if full := env.FullTokenEstimate(); full > feats.Tokens {
		return full
	}
	return feats.Tokens
}

func (s *Service) plannerTokensFor(ctx context.Context, env *translate.RequestEnvelope, feats translate.RoutingFeatures) int {
	if !plannerConfigFor(ctx, s.continuityConfig.Planner).CorrectedEconomics {
		return feats.Tokens
	}
	return plannerInputTokens(env, feats)
}

const policyPinTier = "policy_pin"

func downgradeShadowLogFields(res routingpolicy.TurnRoute) []any {
	return []any{
		"authoritative_downgrade_served", res.DowngradeShadow.Served,
		"downgrade_votes", res.DowngradeShadow.Votes,
		"downgrade_shadow_hysteresis_would_hold", res.DowngradeShadow.HysteresisWouldHold,
		"downgrade_shadow_confidence_would_hold", res.DowngradeShadow.ConfidenceWouldHold,
	}
}

func baselineWarmPrefillTokens(r routingpolicy.TurnRoute, requestStart time.Time, cacheCreation, cacheRead int, servedModel, baselineModel string, historyTruncated bool) int {
	if cacheCreation <= 0 || r.PriorServedModel == "" || r.PrefixTrimmed || historyTruncated {
		return 0
	}
	if candidates.BaseModelOf(r.PriorServedModel) == servedModel {
		return 0
	}
	baseline, ok := catalog.ByID(baselineModel)
	if !ok {
		return 0
	}
	if requestStart.Sub(r.PriorServedEndedAt) >= providers.CacheTTLFor(baseline.PrimaryProvider()) {
		return 0
	}
	return min(cacheCreation, max(r.PriorPromptTokens-cacheRead, 0))
}

func isHMMDecision(ports continuity.StrategyPorts, dec router.Decision) bool {
	return ports.Ownership.IsDecision(dec)
}

const policyDeadlineFallbackReason = "policy_deadline_last_known_good"

func isPolicyDeadlineErr(err error) bool {
	if err == nil {
		return false
	}
	if !errors.Is(err, router.ErrHMMUnavailable) {
		return false
	}
	return errors.Is(err, context.DeadlineExceeded) ||
		errors.Is(err, context.Canceled) ||
		errors.Is(err, router.ErrPolicyTransportUnavailable)
}

var utilityPurposes = map[turntype.TurnType]inference.Purpose{
	turntype.TitleGen:         inference.PurposeTitleGeneration,
	turntype.Probe:            inference.PurposeProbe,
	turntype.SubAgentDispatch: inference.PurposeSubAgentDispatch,
}

func dispatchOrigin(r routingpolicy.TurnRoute, decision router.Decision) policy.OverrideSource {
	if r.Origin != "" && decision.Model == r.Decision.Model && decision.Provider == r.Decision.Provider {
		return r.Origin
	}
	return dispatch.RoutedOrigin(decision, r.HardPinned, r.StickyHit)
}

func isHardPinnedTurn(ctx context.Context, s *Service, strategy router.Strategy, tt turntype.TurnType) bool {
	return s.routing.HardPins().PinsTurn(tt, func() bool {
		return flags.BoolOr(ctx, flags.KeyHardPinExplore, s.routing.HardPins().Explore) && !s.strategyPorts.Ownership.Owns(strategy)
	})
}

func isUnpinnedScoredTurn(tt turntype.TurnType) bool {
	return tt == turntype.Classifier || tt == turntype.Recap || tt == turntype.TitleGen
}

func (s *Service) routeWithoutPin(
	ctx context.Context, strategy router.Strategy,
	req router.Request,
	res routingpolicy.TurnRoute,
	reqHeaders http.Header,
	forceModelFound bool,
	forceModelPin sessionpin.Pin,
) (routingpolicy.TurnRoute, error) {
	if forceModelFound && res.TurnType != turntype.Classifier && candidates.ForcedPinEligible(forceModelPin, req) {
		res.ServeForceModelPin(forceModelPin)
		return res, nil
	}
	req.Session.PolicyTurnContext = buildPolicyTurnContext(req, res, sessionpin.Pin{}, sessionpin.Pin{}, s.clock.Now())
	if dec, ok := s.usageBypassDecision(ctx, reqHeaders, req, nil, res.TurnType); ok {
		res.Decision = dec
		res.UsageBypass = true
		return res, nil
	}
	if dec, ok := s.classifierModelDecision(ctx, req, res.TurnType); ok {
		res.Decision = dec
		res.CallerModelPassthrough = true
		res.Origin = policy.OverrideSourceDeployment
		return res, nil
	}
	decision, err := s.routeFor(ctx, strategy, req)
	if err != nil {
		if s.routing.Deadline().Fallback && isPolicyDeadlineErr(err) &&
			servePolicyDeadlineFallback(ctx, s, &res, err, req, routingpolicy.SessionPins{}, nil) {
			return res, nil
		}
		return res, err
	}
	res.Decision = decision
	res.Fresh = decision
	return res, nil
}

func (s *Service) classifierModelDecision(ctx context.Context, req router.Request, tt turntype.TurnType) (router.Decision, bool) {
	if tt != turntype.Classifier || subscriptionStateModelsEnabled(ctx) || !catalog.PermittedBy(req.ProductEligibility, req.RequestedModel) {
		return router.Decision{}, false
	}
	dec, err := s.callerModelPassthroughDecision(ctx, req)
	if err != nil || !s.engine.Clients().Has(dec.Provider) {
		return router.Decision{}, false
	}
	dec.Reason = reasonClassifierRequestedModel
	return dec, true
}

func authoritativePolicyTurn(tt turntype.TurnType) bool {
	return tt == turntype.MainLoop || tt == turntype.ToolResult
}

func withAutomaticExclusions(req HardPinRequest, automaticExcluded map[string]struct{}) HardPinRequest {
	req.ExcludedModels = candidates.MergeExcludedModels(req.ExcludedModels, automaticExcluded)
	return req
}

func policyPinServed(ctx context.Context, res routingpolicy.TurnRoute) error {
	pin, pinned := router.HonouredPolicyPin(ctx)
	if !pinned || len(res.Purpose) > 0 {
		return nil
	}
	if res.Decision.Metadata == nil || !res.Decision.Metadata.PolicyPinHonoured {
		return fmt.Errorf("turn served by %q (%s), not by policy pin %s: %w", res.Decision.Model, res.PinTier, pin, router.ErrPolicyPinUnavailable)
	}
	return nil
}

func (s *Service) runTurnLoop(
	ctx context.Context,
	env *translate.RequestEnvelope,
	feats translate.RoutingFeatures,
	turnReq turnRequest,
	subAgentHint string,
	reqHeaders http.Header,
	req router.Request,
) (res routingpolicy.TurnRoute, routeErr error) {
	strategy, apiKeyID, installationID, subAgentHint := turnReq.Strategy, turnReq.APIKeyID, turnReq.InstallationID, subAgentHintForRequest(ctx, subAgentHint)
	shadowStartedAt, sessionPins := s.clock.Now(), routingpolicy.NewSessionPins(s.pinStore, s.clock.Now, strategy)
	defer func() {
		if routeErr == nil {
			routeErr = policyPinServed(ctx, res)
			if routeErr == nil {
				logAuthoritativeUpgrade(ctx, res)
			}
		}
		if routeErr != nil && agreementShadowEnabled(ctx) {
			key := deriveSessionKeyForRequest(ctx, env, apiKeyID)
			params := turnrecord.InsertTelemetryParams{InstallationID: installationID.String(), RequestID: observability.RequestIDFromContext(ctx),
				Timestamp: shadowStartedAt, SessionKey: key[:], Role: res.PinRole,
				TurnType: string(turntype.Detect(env, feats, subAgentHint, openCodeCaller(requestcontext.ClientIdentityFrom(ctx)))), ErrorClass: turnrecord.TurnErrorRoutingRefused}
			applyAgreementShadowTelemetry(s.strategyPorts, ctx, &params, res)
			if params.AgreementShadow != nil {
				log := observability.FromContext(ctx)
				observability.SafeGoContext(ctx, log, 5*time.Second, "agreementShadowRoutingFailure", func(shadowCtx context.Context) {
					s.recordAgreementShadow(shadowCtx, log, params)
				})
			}
		}
	}()
	log := observability.FromContext(ctx)
	req = withRoutingTranslationRequirements(ctx, env, req)
	isolatedSearch, _ := ctx.Value(codexWebSearchContextKey{}).(bool)
	var threadSessionKey [sessionpin.SessionKeyLen]byte
	if !isolatedSearch {
		threadSessionKey = deriveSessionKeyForRequest(ctx, env, apiKeyID)
		req.TranslationRequirements = s.scopeSearchRequirement(threadSessionKey, searchUseEnvelope(ctx, env), req.TranslationRequirements)
	}
	req, compatibilityErr := s.applyTranslationPlan(ctx, req)
	if compatibilityErr != nil {
		return routingpolicy.TurnRoute{}, compatibilityErr
	}
	if planHasDedicatedServingPolicy(ctx) {
		req.ForceCluster = ""
	}
	ctx = context.WithValue(ctx, translationPlanAppliedContextKey{}, true)
	req.Candidates.AutomaticExcludedModels = s.globalAutomaticExcludedModels(ctx)
	req.ClientApp = requestcontext.ClientIdentityFrom(ctx).ClientApp
	if transforms, ok := ctx.Value(responsesTransformsContextKey{}).([]translate.ResponseTransform); ok {
		for _, transform := range transforms {
			if metrics := s.translationMetrics; metrics != nil {
				metrics.RecordTranslationTransform(
					ctx,
					transform.Code,
					transform.Action,
					string(req.TranslationRequirements.SourceFormat),
					string(s.translationCompatibilityMode),
				)
			}
			telemetry.RecordLog(ctx, telemetry.LogRecord{
				Name: "translation.transform",
				Time: s.clock.Now(),
				Attrs: telemetry.NewAttrBuilder(5).
					String("translation.code", transform.Code).
					String("translation.action", transform.Action).
					String("translation.source_format", string(req.TranslationRequirements.SourceFormat)).
					String("translation.mode", string(s.translationCompatibilityMode)).
					String("translation.path", transform.Path).
					Build(),
			})
		}
	}
	req.OrganizationID, _ = ctx.Value(requestcontext.ExternalIDContextKey{}).(string)
	if installationID != uuid.Nil {
		req.InstallationID = installationID.String()
	}
	res = newTurnRoute(ctx, env, feats, req.EnabledProviders, installationID, strategy, subAgentHint)
	res.AuthoritativePerTurn = authoritativePolicyTurn(res.TurnType) &&
		s.authoritativePerTurnSelection(ctx, strategy)
	if !isolatedSearch {
		req.TaskDomain = taskDomainInput(ctx, env, apiKeyID, res.TurnType)
	}
	res.PinRole = roleForTier(res.RequestedTier)

	if isolatedSearch {
		req.ForceModel = ""
		res.HardPinned = true
		ctx, decision, passthrough, err := s.passthroughDecision(ctx, req)
		if passthrough {
			res.Decision = decision
			res.CallerModelPassthrough = true
			return res, err
		}
		return s.routeWithoutPin(ctx, strategy, req, res, reqHeaders, false, sessionpin.Pin{})
	}
	forceModelSessionKey := deriveForceModelSessionKeyForRequest(ctx, env, apiKeyID, threadSessionKey)
	forceModelPin := sessionpin.Pin{}
	forceModelFound := false
	forceModelCleared := false
	if req.ForceModel != "" {
		canonicalModel, provider, known, effort := resolveForceModelWithEffort(req.ForceModel)
		if !known {
			return res, &ForcedModelUnknownError{Model: req.ForceModel}
		}
		forceModelPin = sessionpin.Pin{
			SessionKey:     forceModelSessionKey,
			Role:           forceModelSessionRole,
			InstallationID: installationID,
			Provider:       provider,
			Model:          canonicalModel,
			Effort:         effort,
			Reason:         translate.ReasonUserForceModel,
			PinnedUntil:    routingpolicy.PinNeverExpires,
		}
		forceModelFound = true
	}
	if !forceModelFound {
		forceModelPin, forceModelFound, forceModelCleared = (requestSubsetForcePins{ctx, &res}).load(routingpolicy.NewForceModelPins(s.pinStore, s.clock.Now).Load(ctx, forceModelSessionKey, sessionKeyHex(threadSessionKey), turntype.IsSubAgent(env, subAgentHint, openCodeCaller(requestcontext.ClientIdentityFrom(ctx)))))
	}
	if forcePinBindsNonClassifierTurn(forceModelFound, res.TurnType) {
		binding, refusal := (forceModelResolver{s: s}).servedBinding(ctx, forceModelPin.Model, forceModelPin.Provider, req.EnabledProviders)
		if refusal != nil {
			return res, refusal
		}
		forceModelPin.Provider = binding
		req.Candidates.ExcludedModels = s.readmitForcedModel(ctx, req, env, feats, forceModelPin)
	}
	if !forceModelFound && authoritativePolicyTurn(res.TurnType) {
		if probe, release, claimed := s.claimOverloadProbe(ctx, req); claimed {
			ctx = withOverloadProbe(ctx, probe)
			res.OverloadProbe = &probe
			res.CooldownProbeReleases = append(res.CooldownProbeReleases, release)
			req.Candidates.AutomaticExcludedModels = s.globalAutomaticExcludedModels(ctx)
		}
	}
	if !forceModelFound {
		var decision router.Decision
		var passthrough bool
		var err error
		ctx, decision, passthrough, err = s.passthroughDecision(ctx, req)
		if err != nil {
			return res, err
		}
		if passthrough {
			res.Decision = decision
			res.CallerModelPassthrough = true
			return res, nil
		}
	}
	if router.ClassifiesThreads(res.Strategy) {
		return s.runClassifierTurn(ctx, strategy, req, res, threadSessionKey)
	}
	log.Info("turnloop classified",
		"turn_type", string(res.TurnType),
		"requested_tier", res.RequestedTier.String(),
		"pin_role", res.PinRole,
		"sub_agent_hint", subAgentHint,
	)

	automaticProbe := res.TurnType == turntype.Probe && !s.routing.HardPins().ExplicitUtility &&
		(req.RequestedModel == "" || req.RequestedModel == automaticProbeModel || router.IsRoutingModel(req.RequestedModel))
	if _, pinned := router.HonouredPolicyPin(ctx); pinned && (!isHardPinnedTurn(ctx, s, strategy, res.TurnType) || automaticProbe) {
		if s.pinStore != nil && !isUnpinnedScoredTurn(res.TurnType) && !automaticProbe {
			res.SessionKey = threadSessionKey
			_, _, res.SessionFirstTurn = sessionPins.LoadWithStoreState(ctx, res.SessionKey, res.PinRole)
		}
		req.Session.PolicyTurnContext = buildPolicyTurnContext(req, res, sessionpin.Pin{}, sessionpin.Pin{}, s.clock.Now())
		decision, err := s.routeFor(ctx, strategy, req)
		if err != nil {
			return res, err
		}
		res.Decision = decision
		res.Fresh = decision
		res.PinTier = policyPinTier
		log.Info("turnloop served by policy pin", "decision_model", decision.Model, "decision_provider", decision.Provider)
		return res, nil
	}

	sessionForceControlFound := forceModelFound

	hardPinnedTurn := isHardPinnedTurn(ctx, s, strategy, res.TurnType)
	if s.pinStore != nil && hardPinnedTurn && !forceModelFound && !forceModelCleared {
		legacyPin, found := sessionPins.Load(ctx, threadSessionKey, res.PinRole)
		if found && routingpolicy.IsUserForcedReason(legacyPin.Reason) && (requestSubsetForcePins{ctx, &res}).serves(legacyPin) {
			binding, refusal := (forceModelResolver{s: s}).servedBinding(ctx, legacyPin.Model, legacyPin.Provider, req.EnabledProviders)
			if refusal != nil {
				return res, refusal
			}
			legacyPin.Provider = binding
			forceModelPin, forceModelFound = legacyPin, true
			req.Candidates.ExcludedModels = s.readmitForcedModel(ctx, req, env, feats, forceModelPin)
		}
	}
	if _, policyPinned := router.HonouredPolicyPin(ctx); !forceModelFound && !policyPinned {
		decision, passthrough, err := s.blindExperimentPassthroughDecision(ctx, req)
		if err != nil {
			return res, err
		}
		if passthrough {
			res.Decision = decision
			res.CallerModelPassthrough = true
			return res, nil
		}
	}
	if hardPinnedTurn && !automaticProbe {
		purpose, registered := utilityPurposes[res.TurnType]
		if !registered {
			return res, fmt.Errorf("hard-pinned turn type %q has no inference purpose", res.TurnType)
		}
		res.Purpose = purpose
	}
	if hardPinnedTurn {
		return (&hardPinnedTurnServing{s: s, log: log, strategy: strategy, req: req, res: res, sessionPins: sessionPins, threadSessionKey: threadSessionKey, installationID: installationID, forceModelPin: forceModelPin, forceModelFound: forceModelFound, automaticProbe: automaticProbe, reqHeaders: reqHeaders}).resolve(ctx)
	}

	if !forceModelFound && env.IsNativeWebSearchSubTurn() {
		if decision, ok := s.usageBypassDecision(ctx, reqHeaders, req, nil, res.TurnType); ok {
			res.SessionKey = threadSessionKey
			res.Decision = decision
			res.UsageBypass = true
			return res, nil
		}

		if decision, ok := candidates.NativeWebSearchPassthrough(req, s.baselineFor(ctx, req.RequestedModel)); ok {
			res.SessionKey = threadSessionKey
			res.Decision = decision
			res.HardPinned = true
			res.PinTier = candidates.NativeWebSearchPassthroughReason
			log.Info("Native web-search sub-turn passed through to requested model", "model", decision.Model, "provider", decision.Provider)
			return res, nil
		}
	}

	if isUnpinnedScoredTurn(res.TurnType) {
		return s.routeWithoutPin(ctx, strategy, req, res, reqHeaders, forceModelFound, forceModelPin)
	}
	if res.TurnType == turntype.Compaction {
		return s.routeCompaction(ctx, req, res, reqHeaders, routingpolicy.SessionTarget{Strategy: strategy, InstallationID: installationID, SessionKey: threadSessionKey}, forceModelFound, forceModelPin)
	}

	sessionKey := threadSessionKey

	res.PrefixTrimmed = checkHistoryTrim(
		ctx, s.lifecycle.Compaction(), sessionKey, installationID, res.PinRole,
		feats.MessageCount, len(env.AssistantToolCallSignatures()),
	)
	prefixBroken := s.routing.ResolvePrefixTrimFreeSwitch(ctx) && res.PrefixTrimmed
	res.PrefixBroken = prefixBroken
	if res.PrefixTrimmed {
		log.Info("turnloop detected client history trim",
			"message_count", feats.MessageCount,
			"free_switch_armed", prefixBroken,
		)
	}

	if routesWithoutSessionPin(s.pinStore, req) {
		return s.routeWithoutPin(ctx, strategy, req, res, reqHeaders, forceModelFound, forceModelPin)
	}

	res.SessionKey = sessionKey

	pin, pinFound, noStoredState := sessionPins.LoadWithStoreState(ctx, res.SessionKey, res.PinRole)
	res.SessionFirstTurn = noStoredState
	clearedPinReason := routingpolicy.ClearedPinReason(pin, pinFound)
	switchHistory := loadSwitchHistory(ctx, s.strategyPorts, sessionPins, res.SessionKey, res.PinRole)
	forceHistory := sessionpin.Pin{}
	if forceModelFound || forceModelCleared {
		forceHistory = s.loadForceModelHistory(ctx, res.SessionKey, res.PinRole)
	}
	if !forceModelFound && !forceModelCleared && pinFound && routingpolicy.IsUserForcedReason(pin.Reason) && (requestSubsetForcePins{ctx, &res}).serves(pin) {
		binding, refusal := (forceModelResolver{s: s}).servedBinding(ctx, pin.Model, pin.Provider, req.EnabledProviders)
		if refusal != nil {
			return res, refusal
		}
		pin.Provider = binding
		forceModelPin, forceModelFound = pin, true
		req.Candidates.ExcludedModels = s.readmitForcedModel(ctx, req, env, feats, forceModelPin)
	}
	if pinFound && routingpolicy.IsUserForcedReason(pin.Reason) && (requestSubsetForcePins{ctx, &res}).suppressed(pin, forceModelCleared) {
		pinFound = false
		pin = sessionpin.Pin{}
	}
	commandContinuation := sessionpin.Pin{}
	commandContinuationFound := false
	if res.TurnType == turntype.MainLoop {
		commandContinuation, commandContinuationFound = postCommandContinuation(s, strategy).Consume(ctx, res.SessionKey, res.PinRole)
	}
	if pinFound && routingpolicy.IsUserForcedReason(pin.Reason) {
		binding, refusal := (forceModelResolver{s: s}).servedBinding(ctx, pin.Model, pin.Provider, req.EnabledProviders)
		if refusal != nil {
			log.Warn("turnloop: forced pin refers to an excluded model",
				"pin_model", pin.Model,
				"pin_provider", pin.Provider,
				"reason", refusal.Reason,
			)
			return res, refusal
		}
		pin.Provider = binding
	}
	forcedProvider := ""
	if forceModelFound {
		forcedProvider = forceModelPin.Provider
	} else if pinFound && routingpolicy.IsUserForcedReason(pin.Reason) {
		forcedProvider = pin.Provider
	}
	if disabledProviders := candidates.SessionDisabledProviders(pin.DisabledProviders, switchHistory.DisabledProviders, forcedProvider); len(disabledProviders) > 0 {
		res.SessionDisabledProviders = disabledProviders
		req.EnabledProviders = candidates.WithoutProviders(req.EnabledProviders, disabledProviders)
	}
	demoted := sessionDemotedModels(ctx, s, env, &res, pin, switchHistory)
	res.SessionStrikeReadmitModels = harnessSafeModels(imageSafeModels(demoted, req.ImageCount), req.HasTools)
	if s.throttling.RateLimit.Transient(ctx) && (!forceModelFound || !candidates.ForcedPinEligible(forceModelPin, req)) {
		ctx, demoted = applyDemotionCooldowns(ctx, s, &req, &res, demoted, mergeDemotionCooldowns(pin.DemotionCooldowns, switchHistory.DemotionCooldowns))
	}
	if len(demoted) > 0 {
		res.SessionDemotedModels = demoted
		for _, model := range demoted {
			req.Candidates.AutomaticExcludedModels = addToSet(req.Candidates.AutomaticExcludedModels, model)
		}
	}
	applySwitchHistory(&res, pin, switchHistory, forceHistory)
	req, res.ObservedOverflowModels = s.excludeObservedOverflowModels(ctx, req, res, max(contextWindowOutputReserve, feats.MaxTokens))
	req.Session.PolicyTurnContext = buildPolicyTurnContext(req, res, pin, switchHistory, s.clock.Now())
	res.EscalateEffort = pinFound && !pin.LastTurnEndedAt.IsZero() &&
		(pin.LastOutputTokens == 0 || pin.ConsecutiveUpstreamErrors > 0)
	if pinFound {
		res.PinTurnCount = pin.TurnCount + 1
		res.PinFirstPinnedAt = pin.FirstPinnedAt
		routingpolicy.ApplyPinEvidence(s.strategyPorts, &res, pin, s.clock.Now())
		log.Info("turnloop pin lookup hit",
			"pin_model", pin.Model,
			"pin_provider", pin.Provider,
			"pin_reason", pin.Reason,
			"pin_age_s", res.PinAgeSec,
			"pin_cache_warm", routingpolicy.CacheWarm(pin, s.clock.Now()),
			"last_output_tokens", pin.LastOutputTokens,
			"session_ever_switched", pin.HasEverSwitched,
		)
	} else {
		log.Info("turnloop pin lookup miss", "role", res.PinRole)
	}

	forcedTierFloor := catalog.TierUnknown
	if forceModelFound {
		served, tierFloor := routingpolicy.ServeForceModelPinTurn(ctx, &req, &res, forceModelPin, forceHistory, sessionPins, s.clock.Now())
		if served {
			return res, nil
		}
		forcedTierFloor = tierFloor
		if !sessionForceControlFound || routingpolicy.IsUserForcedReason(pin.Reason) {
			pinFound = false
			pin = sessionpin.Pin{}
		}
	}
	if pinFound && routingpolicy.IsUserForcedReason(pin.Reason) {
		served, tierFloor := routingpolicy.ServeUserForcedPinTurn(ctx, &req, &res, pin, sessionPins)
		if served {
			return res, nil
		}
		forcedTierFloor = tierFloor
		pinFound = false
		pin = sessionpin.Pin{}
	}

	reusable := turnPin{pin: pin, found: pinFound}
	dropPinRuledOutLastTurn(ctx, s, env, &req, &res, &reusable, switchHistory)
	screenPinContextWindow(ctx, s, env, feats, &res, &req, &reusable)
	screenPinForRequest(ctx, req, &reusable)
	pin, pinFound = reusable.pin, reusable.found
	if !pinFound {
		clearPinEvidence(&res)
	}

	if commandContinuationFound && clearedPinReason != "" {
		log.Info("discarding post-command continuation after source pin clear",
			"clear_reason", clearedPinReason,
			"pin_model", commandContinuation.Model,
			"pin_provider", commandContinuation.Provider,
		)
		commandContinuationFound = false
	}
	if commandContinuationFound && candidates.AutomaticPinEligible(commandContinuation, req) {
		decision := commandContinuation.Decision()
		res.Decision = decision
		res.StickyHit = true
		res.PinTier = "post_command_continuation"
		res.PinModel = commandContinuation.Model
		res.PinAgeSec = routingpolicy.PinAge(commandContinuation, s.clock.Now())
		if forceModelCleared {
			applySwitchHistory(&res, commandContinuation, switchHistory, forceHistory, forceModelPin)
		} else {
			applySwitchHistory(&res, commandContinuation, switchHistory, forceHistory)
		}
		res.EscalateEffort = !commandContinuation.LastTurnEndedAt.IsZero() &&
			(commandContinuation.LastOutputTokens == 0 || commandContinuation.ConsecutiveUpstreamErrors > 0)
		log.Info("turnloop used one-shot post-command continuation",
			"pin_model", commandContinuation.Model,
			"pin_provider", commandContinuation.Provider,
		)
		sessionPins.Refresh(ctx, installationID, res.SessionKey, commandContinuation, res.PinRole, decision)
		return res, nil
	}

	if dec, ok := s.usageBypassDecision(ctx, reqHeaders, req, res.SessionDemotedModels, res.TurnType); ok {
		res.Decision = dec
		res.UsageBypass = true
		return res, nil
	}

	if s.strategyPorts.Ownership.Owns(strategy) && pinFound && res.AuthoritativePerTurn && req.ForceCluster == "" &&
		escalation.Rank(escalation.Group(s.strategyPorts.Facts.PinStateOf(pin).PolicyGroup)) >= 0 && s.hmmConfig.ResolveAuthoritativeUpgradeSlidingThreshold(ctx) {
		req.Session.SlidingThresholdPinGroup = escalation.Group(s.strategyPorts.Facts.PinStateOf(pin).PolicyGroup)
	}
	return sessionTurnFor(ctx, s, sessionTurnInput{
		env: env, feats: feats, strategy: strategy, req: req, pin: pin, pinFound: pinFound, switchHistory: switchHistory,
		prefixBroken: prefixBroken, sessionPins: sessionPins, installationID: installationID, reqHeaders: reqHeaders,
		forcedTier: forcedTierFloor,
	}).RouteEscalated(ctx, s.escalationHelper(), s.escalationFacts(ctx, env, res, apiKeyID), res)
}

func modelExcludedForRecoveryProbe(req router.Request, model string) bool {
	if _, excluded := req.Candidates.ExcludedModels[model]; excluded || candidates.AutomaticallyDisabled(req, model) {
		return true
	}
	if len(req.GatewayProviders) > 0 {
		if _, available := gatewayProviderFor(model, req.CustomBindings, req.GatewayProviders); !available {
			return true
		}
	} else if req.EnabledProviders != nil && len(catalog.EnumerateBindingsWithCustomPreferring(model, req.EnabledProviders, req.CustomBindings, req.PreferredProvider)) == 0 {
		return true
	}
	return req.HasImages && (!catalog.AcceptsImages(model) ||
		req.ImageCount > 0 && !catalog.AcceptsImageCount(model, req.ImageCount, req.EnabledProviders))
}

func roleForTier(t catalog.Tier) string {
	switch t {
	case catalog.TierLow:
		return sessionpin.DefaultRole + "_low"
	case catalog.TierMid:
		return sessionpin.DefaultRole + "_mid"
	case catalog.TierHigh:
		return sessionpin.DefaultRole + "_high"
	default:
		return sessionpin.DefaultRole
	}
}

func switchHistoryFromPins(pins ...sessionpin.Pin) (string, bool) {
	latestTurn, sessionEverSwitched := latestServedTurn(pins...)
	return latestTurn.LastServedModel, sessionEverSwitched
}

func applySwitchHistory(r *routingpolicy.TurnRoute, pins ...sessionpin.Pin) {
	latestTurn, sessionEverSwitched := latestServedTurn(pins...)
	r.PriorServedModel = latestTurn.LastServedModel
	r.PriorServedEndedAt = latestTurn.LastTurnEndedAt
	r.PriorPromptTokens = routingpolicy.PriorPromptTokens(latestTurn)
	r.SessionEverSwitched = sessionEverSwitched
	cals := make([]sessionpin.TokenizerCalibration, 0, len(pins))
	for _, pin := range pins {
		cals = append(cals, pin.TokenizerCalibration)
	}
	r.TokenizerCalibration = sessionpin.MergeTokenizerCalibrations(cals...)
}

func latestServedTurn(pins ...sessionpin.Pin) (sessionpin.Pin, bool) {
	var latest sessionpin.Pin
	sessionEverSwitched := false
	seenModel := ""
	for _, pin := range pins {
		sessionEverSwitched = sessionEverSwitched || pin.HasEverSwitched
		if pin.LastServedModel == "" {
			continue
		}
		if seenModel != "" && seenModel != pin.LastServedModel {
			sessionEverSwitched = true
		}
		seenModel = pin.LastServedModel
		if latest.LastServedModel == "" || pin.LastTurnEndedAt.After(latest.LastTurnEndedAt) {
			latest = pin
		}
	}
	return latest, sessionEverSwitched
}

func buildPolicyTurnContext(
	req router.Request,
	res routingpolicy.TurnRoute,
	activePin, switchHistory sessionpin.Pin,
	now time.Time,
) *router.PolicyTurnContext {
	previous := activePin
	if switchHistory.LastServedModel != "" &&
		(previous.LastServedModel == "" ||
			switchHistory.LastTurnEndedAt.After(previous.LastTurnEndedAt)) {
		previous = switchHistory
	}
	cacheState := router.PolicyCacheStateUnknown
	var priorOutputTokens *int
	if !previous.LastTurnEndedAt.IsZero() {
		cacheState = router.PolicyCacheStateCold
		if routingpolicy.CacheWarm(previous, now) && !res.PrefixTrimmed && !req.HistoryTruncated {
			cacheState = router.PolicyCacheStateWarm
		}
		outputTokens := previous.LastOutputTokens
		priorOutputTokens = &outputTokens
	}
	userTurns := 0
	for _, message := range req.ConversationMessages {
		if strings.EqualFold(message.Role, "user") {
			userTurns++
		}
	}
	visibleTurnIndex := max(userTurns-1, 0)
	sessionTurnCount := max(activePin.TurnCount, switchHistory.TurnCount)
	previousProvider := ""
	if res.PriorServedModel != "" {
		previousProvider = previous.Provider
	}
	return &router.PolicyTurnContext{
		VisibleTurnIndex:    visibleTurnIndex,
		SessionTurnCount:    sessionTurnCount,
		TurnType:            string(res.TurnType),
		PreviousServedModel: res.PriorServedModel,
		PreviousProvider:    previousProvider,
		CacheState:          cacheState,
		PriorOutputTokens:   priorOutputTokens,
		SessionEverSwitched: res.SessionEverSwitched,
		HistoryTruncated:    req.HistoryTruncated || res.PrefixTrimmed,
	}
}

func forcePinBindsNonClassifierTurn(found bool, tt turntype.TurnType) bool {
	return found && tt != turntype.Classifier
}
