package proxy

import (
	"cmp"
	"context"
	"errors"
	"maps"
	"net/http"
	"slices"
	"time"

	"weave-os/router/internal/credentials"
	"weave-os/router/internal/dispatch"
	"weave-os/router/internal/observability"
	"weave-os/router/internal/providers"
	"weave-os/router/internal/requestcontext"
	"weave-os/router/internal/router"
	"weave-os/router/internal/router/candidates"
	"weave-os/router/internal/router/catalog"
	"weave-os/router/internal/router/policy"
)

type subscriptionStateAllowedModelsKey struct{}

func subscriptionStateModelsEnabled(ctx context.Context) bool {
	enabled, _ := ctx.Value(requestcontext.InstallationSubscriptionStateModelsEnabledContextKey{}).(bool)
	return !credentials.SubscriptionFundingOutOfPlayForRequest(ctx) &&
		(enabled || openRouterOverflowEnabled(ctx) ||
			len(installationSubscriptionModelsWhenActiveFromContext(ctx)) > 0 ||
			len(installationSubscriptionModelsWhenInactiveFromContext(ctx)) > 0)
}

func (s *Service) subscriptionStateRequest(ctx context.Context, req router.Request, models []string) (context.Context, router.Request) {
	req = candidates.ReadmitForcedContextEstimate(req, req.ForceModel)
	allowed := make(map[string]struct{})
	for _, model := range models {
		if subscriptionRequestAdmits(req, model) {
			allowed[model] = struct{}{}
		}
	}
	ctx = context.WithValue(ctx, subscriptionStateAllowedModelsKey{}, allowed)
	req.Candidates.AllowedModels = allowed
	req.Candidates.ExcludedModels = candidates.MergeExcludedModels(req.Candidates.ExcludedModels, s.excludedModelsForRequest(ctx))
	return ctx, req
}

func subscriptionRequestAdmits(req router.Request, model string) bool {
	if _, excluded := req.Candidates.ExcludedModels[model]; excluded {
		return false
	}
	if _, excluded := req.Candidates.AutomaticExcludedModels[model]; excluded && model != req.ForceModel {
		return false
	}
	if _, excluded := req.Candidates.SafetyExcludedModels[model]; excluded {
		return false
	}
	if _, excluded := req.Candidates.UnsignedHistoryExcludedModels[model]; excluded {
		return false
	}
	if req.Candidates.AllowedModels != nil && model != req.ForceModel {
		if _, permitted := req.Candidates.AllowedModels[model]; !permitted {
			return false
		}
	}
	return true
}

func admittedBy(req router.Request) func(string) bool {
	req = candidates.ReadmitForcedContextEstimate(req, req.ForceModel)
	return func(model string) bool { return subscriptionRequestAdmits(req, model) }
}

func subscriptionLaneContextOverflowed(req router.Request, models []string) bool {
	if len(req.Candidates.ContextWindowExcludedModels) == 0 {
		return false
	}
	req = candidates.ReadmitForcedContextEstimate(req, req.ForceModel)
	contextModels := make([]string, 0, len(models))
	for _, model := range models {
		if _, overflowed := req.Candidates.ContextWindowExcludedModels[model]; overflowed {
			contextModels = append(contextModels, model)
		}
	}
	req.Candidates.ExcludedModels = candidates.WithoutModels(req.Candidates.ExcludedModels, contextModels)
	req.Candidates.SafetyExcludedModels = candidates.WithoutModels(req.Candidates.SafetyExcludedModels, contextModels)
	for _, model := range contextModels {
		if subscriptionRequestAdmits(req, model) {
			return true
		}
	}
	return false
}

func subscriptionLaneOverflow(req router.Request, allowed map[string]struct{}, models []string, existing error) error {
	if existing != nil || len(allowed) > 0 || !subscriptionLaneContextOverflowed(req, models) {
		return existing
	}
	return policy.ErrContextWindowExceeded
}

func subscriptionAttemptRequest(ctx context.Context, s *Service, request router.Request, headers http.Header, includedModels []string, hasFixedTarget bool) (context.Context, router.Request, []string, bool) {
	attemptModels, lastResort := sessionAttemptModels(ctx, s, headers, includedModels, hasFixedTarget, admittedBy(request))
	attemptCtx, attemptReq := s.subscriptionStateRequest(ctx, request, attemptModels)
	if len(attemptReq.Candidates.AllowedModels) == 0 && len(attemptModels) < len(lastResort) {
		if canSkipHeldPoolToPaid(ctx, s, request) {
			markHeldPoolsUnavailable(ctx, s, lastResort)
			return attemptCtx, attemptReq, lastResort, true
		}
		attemptCtx, attemptReq = s.subscriptionStateRequest(ctx, request, lastResort)
	}
	return attemptCtx, attemptReq, lastResort, false
}

func (s *Service) memberPickPaidContext(ctx context.Context, req router.Request, headers http.Header, pick router.Decision, includedModels []string) (context.Context, bool) {
	if slices.Contains(includedModels, pick.Model) || !memberSelectedModel(ctx, pick.Model) {
		return ctx, false
	}
	if !slices.Contains(installationSubscriptionModelsWhenInactiveFromContext(ctx), pick.Model) {
		paidModels, _ := ctx.Value(requestcontext.InstallationSubscriptionModelsWhenInactiveContextKey{}).([]string)
		ctx = context.WithValue(ctx, requestcontext.InstallationSubscriptionModelsWhenInactiveContextKey{}, append(slices.Clone(paidModels), pick.Model))
	}
	paidModels := installationSubscriptionModelsWhenInactiveFromContext(ctx)
	if !slices.Contains(paidModels, pick.Model) {
		return ctx, false
	}
	paidCtx, paidReq := s.subscriptionStateRequest(ctx, req, paidModels)
	if _, admitted := paidReq.Candidates.AllowedModels[pick.Model]; !admitted {
		return ctx, false
	}
	paidCtx = withIncludedLaneExhausted(paidCtx)
	return ctx, s.subscriptionStatePaidTargetRefusal(paidCtx, headers, paidReq, openRouterOverflowTarget(paidCtx, pick)) == nil
}

func (s *Service) subscriptionStateModelAvailable(ctx context.Context, req router.Request, headers http.Header, model string) bool {
	entry, known := catalog.ByID(model)
	if !known {
		return false
	}
	for _, binding := range entry.Providers {
		if _, excluded := s.excludedProvidersForRequest(ctx)[binding.Provider]; excluded {
			continue
		}
		if req.EnabledProviders != nil {
			if _, enabled := req.EnabledProviders[binding.Provider]; !enabled {
				continue
			}
		}
		if !s.supportsSubscriptionTransport(binding.Provider) {
			continue
		}
		if seatAdmissionOf(s).mayAdmit(ctx, binding.Provider, model) {
			return true
		}
		resolvedCredentials := s.resolveCredentials(credentials.ClearCredentials(ctx), binding.Provider, model, headers)
		if !credentials.ServedOnSubscription(resolvedCredentials) {
			continue
		}
		if binding.Provider == providers.ProviderAnthropic && !s.claudeSubscriptionExhausted(ctx, headers) ||
			binding.Provider == providers.ProviderOpenAI && !s.codexSubscriptionExhausted(ctx, headers) {
			return true
		}
	}
	return false
}

func readmitSessionStrikes(ctx context.Context, request *router.Request) bool {
	readmit := sessionStrikeReadmitModelsFromContext(ctx)
	if len(readmit) == 0 {
		return false
	}
	excluded := maps.Clone(request.Candidates.AutomaticExcludedModels)
	for _, model := range readmit {
		delete(excluded, model)
	}
	request.Candidates.AutomaticExcludedModels = excluded
	return true
}

func beginSubscriptionStateLane(ctx context.Context, initial router.Decision) context.Context {
	if usage, _ := ctx.Value(credentials.ManagedSubscriptionUsageContextKey{}).(*credentials.ManagedSubscriptionUsage); usage != nil && usage.IntendedModel == "" {
		usage.IntendedModel = initial.Model
	}
	return credentials.WithClientAppRefusalPaidFallback(ctx, initial)
}

func sessionUnavailableModelSet(ctx context.Context, now time.Time) map[string]struct{} {
	sessionUnavailableModels := candidates.ModelSet(sessionDemotedModelsFromContext(ctx))
	if sessionUnavailableModels == nil {
		sessionUnavailableModels = make(map[string]struct{})
	}
	for model, cooldownUntil := range sessionCooldownModelsFromContext(ctx) {
		if cooldownUntil.After(now) {
			sessionUnavailableModels[model] = struct{}{}
		}
	}
	return sessionUnavailableModels
}

func (s *Service) dispatchSubscriptionStateModels(ctx context.Context, in dispatch.FailoverInputs) (int, error) {
	request := *in.SubscriptionStateRequest
	ctx = beginSubscriptionStateLane(ctx, in.InitialDecision)
	request.Candidates.AutomaticExcludedModels = candidates.MergeExcludedModels(request.Candidates.AutomaticExcludedModels, sessionUnavailableModelSet(ctx, s.clock.Now()))
	if in.InitialDecision.UserForcedModel() {
		request.ForceModel = in.InitialDecision.Model
	}
	in.SubscriptionStateRequest = nil
	in.Alternatives = nil
	includedModels := s.includedSubscriptionModels(ctx, request, in.SubscriptionStateHeaders)
	if pickCtx, served := s.memberPickPaidContext(ctx, request, in.SubscriptionStateHeaders, in.InitialDecision, includedModels); served {
		ctx = pickCtx
		includedModels = nil
	}
	ctx, rotationBudget := credentials.WithSubscriptionAdmissionBudget(ctx)
	hasFixedTarget := request.ForceModel != "" || callerModelPassthroughActive(ctx) ||
		in.Origin == policy.OverrideSourceDeployment || in.Origin == policy.OverrideSourceRequest
	readmitted := false
	var includedFailure, includedOverflow error
	var throttleWaited time.Duration
	var spentCodexModels map[string]struct{}
	for len(includedModels) > 0 && rotationBudget.Remaining > 0 {
		attemptCtx, attemptReq, eligibleModels, skipToPaid := subscriptionAttemptRequest(ctx, s, request, in.SubscriptionStateHeaders, includedModels, hasFixedTarget)
		if skipToPaid {
			break
		}
		includedOverflow = subscriptionLaneOverflow(request, attemptReq.Candidates.AllowedModels, eligibleModels, includedOverflow)
		attemptCtx = withSubscriptionAttempt(attemptCtx)
		attemptReq.Candidates.ExcludedModels = candidates.MergeExcludedModels(attemptReq.Candidates.ExcludedModels, spentCodexModels)
		attemptReq.EnabledProviders = make(map[string]struct{})
		excludedProviders := s.excludedProvidersForRequest(ctx)
		for provider := range request.EnabledProviders {
			_, excluded := excludedProviders[provider]
			if s.supportsSubscriptionTransport(provider) && !excluded {
				attemptReq.EnabledProviders[provider] = struct{}{}
			}
		}
		target := in.InitialDecision
		if !hasFixedTarget {
			if provider, engaged := s.usageBypassEngaged(ctx, in.SubscriptionStateHeaders, attemptReq); engaged {
				target.Model = request.RequestedModel
				target.Provider = provider
				target.Reason = reasonUsageBypass
				target.Metadata = nil
			}
		}
		_, permitted := attemptReq.Candidates.AllowedModels[target.Model]
		permitted = permitted && s.supportsSubscriptionTransport(target.Provider)
		if !permitted && !hasFixedTarget {
			var err error
			target, err = s.Route(attemptCtx, attemptReq)
			if err != nil {
				if includedOverflow = cmp.Or(contextOverflowOnly(err), includedOverflow); includedLaneEmpty(err) {
					if !readmitted && readmitSessionStrikes(ctx, &request) {
						readmitted = true
						continue
					}
					break
				}
				return -1, err
			}
		}
		if _, permitted := attemptReq.Candidates.AllowedModels[target.Model]; !permitted || !s.supportsSubscriptionTransport(target.Provider) {
			break
		}
		winner, err := s.dispatchSubscriptionStateTarget(attemptCtx, in, target, true)
		if err == nil || committed(in.Prelude) || ctx.Err() != nil {
			return winner, err
		}
		if !credentials.IsSubscriptionPoolError(err) && !credentials.SubscriptionLaneRefused(err) && !providers.IsRetryable(err) &&
			!credentials.CodexSubscriptionModelRejected(err) && !credentials.AnthropicSubscriptionModelRejected(err) && !credentials.CodexOAuthCredentialRejected(err) && !credentials.AnthropicOAuthCredentialRejected(err) && !credentials.AnthropicClientAppRefused(ctx, err) {
			return winner, err
		}
		if !anotherSeatPoolCanServe(ctx, seatAdmissionOf(s), includedModels, target) && credentials.WaitOutShortSeatThrottle(ctx, target.Provider, target.Model, err, s.clock.Now(), s.engine.RetrySleep(), &throttleWaited) {
			continue
		}
		includedFailure = includedFailureAfter(includedFailure, err, ownCodexLoginRejected(ctx, in.SubscriptionStateHeaders, s.credentials.UsageObserver))
		observability.FromContext(ctx).Info("Subscription model unavailable; selecting another included target", "model", target.Model, "provider", target.Provider)
		credentials.StrikeModelUnlessFundingFailure(ctx, target.Model, err)
		if !hasFixedTarget {
			leaveFailedSubscriptionTarget(ctx, s, in.SubscriptionStateHeaders, target, err)
		}
		includedModels, spentCodexModels = dropFailedIncludedModels(includedModels, target.Model, spentCodexModels, codexPlanSpentForTurn(ctx, in.SubscriptionStateHeaders, s.credentials.UsageObserver, target.Provider, err, s.codexSubscriptionExhausted(ctx, in.SubscriptionStateHeaders)))
		if hasFixedTarget {
			break
		}
	}
	if err := includedLaneVerdict(withUnservedHoldsReleased(ctx, &s.credentials.SessionHolds, request.EnabledProviders, s.clock.Now())); err != nil {
		return -1, flushIncludedLaneVerdict(in, overflowOver(includedOverflow, includedFailure, err))
	}
	if ctx.Err() != nil {
		return -1, ctx.Err()
	}
	paidModels, request := installationSubscriptionModelsWhenInactiveFromContext(ctx), withoutPlanPriority(request)
	paidCtx, paidReq := s.subscriptionStateRequest(ctx, request, paidModels)
	paidCtx = withIncludedLaneExhausted(paidCtx)
	target := in.InitialDecision
	for {
		target = openRouterOverflowTarget(paidCtx, target)
		refusal := s.subscriptionStatePaidTargetRefusal(paidCtx, in.SubscriptionStateHeaders, paidReq, target)
		if refusal == nil {
			break
		}
		if hasFixedTarget {
			return -1, attributeCodexLoginRejection(cmp.Or(includedFailure, refusal))
		}
		if _, permitted := paidReq.Candidates.AllowedModels[target.Model]; permitted {
			request.Candidates.ExcludedModels = candidates.MergeExcludedModels(request.Candidates.ExcludedModels, map[string]struct{}{target.Model: {}})
			paidCtx, paidReq = s.subscriptionStateRequest(paidCtx, request, paidModels)
		}
		if len(paidReq.Candidates.AllowedModels) == 0 {
			return -1, overflowOver(subscriptionLaneOverflow(request, paidReq.Candidates.AllowedModels, paidModels, includedOverflow), includedFailure, emptyPaidPoolErr(ctx, includedFailure, s.clock.Now()))
		}
		var err error
		target, err = s.Route(paidCtx, paidReq)
		if err != nil {
			fallback, ok := s.openRouterOverflowFallbackTarget(paidCtx, paidReq, paidModels, in.InitialDecision)
			if !ok {
				return -1, overflowOver(includedOverflow, includedFailure, includedFailureOr(includedFailure, err))
			}
			target = fallback
		}
	}
	observability.FromContext(ctx).Info("Included subscription targets unavailable; using exhausted model set", "model", target.Model, "provider", target.Provider)
	return s.dispatchSubscriptionStateTarget(paidCtx, in, target, false)
}

func includedFailureOr(includedFailure, paidErr error) error {
	if includedFailure == nil || !paidLaneEmpty(paidErr) {
		return paidErr
	}
	return attributeCodexLoginRejection(includedFailure)
}

func includedLaneEmpty(err error) bool {
	return paidLaneEmpty(err) || errors.Is(err, policy.ErrContextWindowExceeded)
}

func overflowOver(overflow, includedFailure, err error) error {
	if overflow == nil || includedFailure != nil {
		return err
	}
	if paidLaneEmpty(err) || errors.Is(err, policy.ErrContextWindowExceeded) || credentials.IsSubscriptionPoolError(err) {
		return overflow
	}
	return err
}

func contextOverflowOnly(err error) error {
	if errors.Is(err, policy.ErrContextWindowExceeded) {
		return err
	}
	return nil
}

func paidLaneEmpty(err error) bool {
	return errors.Is(err, policy.ErrNoEligibleArm) || errors.Is(err, router.ErrAllowlistEmptiesPool) || errors.Is(err, policy.ErrNoRoutableModels)
}

func (s *Service) includedSubscriptionModels(ctx context.Context, req router.Request, headers http.Header) []string {
	preferred := installationSubscriptionModelsWhenActiveFromContext(ctx)
	candidates := append([]string{}, preferred...)
	for _, entry := range catalog.Models {
		if !slices.Contains(preferred, entry.ID) {
			candidates = append(candidates, entry.ID)
		}
	}
	models := make([]string, 0, len(candidates))
	for _, model := range candidates {
		if req.Candidates.AllowedModels != nil && model != req.ForceModel {
			if _, permitted := req.Candidates.AllowedModels[model]; !permitted {
				continue
			}
		}
		if s.subscriptionStateModelAvailable(ctx, req, headers, model) {
			models = append(models, model)
		}
	}
	return models
}

func (s *Service) subscriptionStatePaidTargetRefusal(ctx context.Context, headers http.Header, paidReq router.Request, target router.Decision) error {
	if _, permitted := paidReq.Candidates.AllowedModels[target.Model]; !permitted {
		return router.ErrAllowlistEmptiesPool
	}
	resolvedCredentials := s.resolveCredentials(credentials.ClearCredentials(ctx), target.Provider, target.Model, headers)
	if credentials.ServedOnSubscription(resolvedCredentials) || credentials.ServedOnCodexSubscription(resolvedCredentials) {
		return router.ErrAllowlistEmptiesPool
	}
	if err := s.subscriptionAPIAuthorization(s.withSubscriptionFundingAuthorization(ctx, headers), target.Provider, target.Model); err != nil {
		return err
	}
	if len(s.subscriptionStateTargetBindings(resolvedCredentials, target)) == 0 {
		return router.ErrAllowlistEmptiesPool
	}
	return nil
}

func (s *Service) dispatchSubscriptionStateTarget(ctx context.Context, in dispatch.FailoverInputs, target router.Decision, usesIncludedSubscription bool) (int, error) {
	ctx = s.resolveCredentials(credentials.ClearCredentials(ctx), target.Provider, target.Model, in.SubscriptionStateHeaders)
	resolvedTargetBindings := s.subscriptionStateTargetBindings(ctx, target)
	if !usesIncludedSubscription && in.OnSubscriptionStatePaidTarget != nil {
		in.OnSubscriptionStatePaidTarget(target, resolvedTargetBindings)
	}
	attempt, err := in.BuildAlternative(target)
	if err != nil {
		return -1, err
	}
	if in.Prelude != nil {
		in.Prelude.Discard()
	}
	in.InitialDecision = target
	in.Attempt = attempt
	in.Bindings = resolvedTargetBindings
	if usesIncludedSubscription {
		in.Bindings = []catalog.ProviderBinding{{Provider: target.Provider}}
		in.DeferFlushOnExhaustion = true
	}
	if in.OnSubscriptionStateTarget != nil {
		in.OnSubscriptionStateTarget(target, in.Bindings)
	} else if in.OnAlternative != nil {
		in.OnAlternative(target)
	}
	winner, err := fallbackFor(s).Dispatch(ctx, in)
	if err == nil && in.SubscriptionStateWinnerProvider != nil && winner >= 0 && winner < len(resolvedTargetBindings) {
		*in.SubscriptionStateWinnerProvider = resolvedTargetBindings[winner].Provider
	}
	return winner, err
}
