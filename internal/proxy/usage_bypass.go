package proxy

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"slices"
	"time"
	"weave-os/router/internal/dispatch"
	"weave-os/router/internal/requestcontext"
	"weave-os/router/internal/routingpolicy"
	"weave-os/router/internal/telemetry/respobserve"

	"weave-os/router/internal/auth"
	"weave-os/router/internal/billing"
	"weave-os/router/internal/credentials"
	"weave-os/router/internal/observability"
	"weave-os/router/internal/providers"
	"weave-os/router/internal/router"
	"weave-os/router/internal/router/candidates"
	"weave-os/router/internal/router/catalog"
	"weave-os/router/internal/router/turntype"
	"weave-os/router/internal/routingpolicy/overrides"
	"weave-os/router/internal/subscriptions"
	"weave-os/router/internal/subscriptions/entitlement"
	"weave-os/router/internal/telemetry"
	"weave-os/router/internal/telemetry/spans"
	"weave-os/router/internal/telemetry/turnrecord"
	"weave-os/router/internal/translate"

	"github.com/google/uuid"
)

const (
	reasonUsageBypass              = "usage_bypass"
	reasonClassifierPassthrough    = "classifier_subscription_passthrough"
	reasonClassifierRequestedModel = "classifier_requested_model"
)

func (s *Service) usageBypassDecision(ctx context.Context, headers http.Header, req router.Request, sessionDemotedModels []string, turnType turntype.TurnType) (router.Decision, bool) {
	if subscriptionStateModelsEnabled(ctx) || !candidates.RequestedModelServable(req, sessionDemotedModels) {
		return router.Decision{}, false
	}
	provider, reason, engaged := s.subscriptionPassthroughEngaged(ctx, headers, req, turnType)
	if !engaged {
		return router.Decision{}, false
	}
	return candidates.RequestedModelDecision(req, provider, reason), true
}

func (s *Service) subscriptionPassthroughEngaged(ctx context.Context, headers http.Header, req router.Request, turnType turntype.TurnType) (provider, reason string, engaged bool) {
	if provider, ok := s.classifierPassthroughEngaged(ctx, headers, req, turnType); ok {
		return provider, reasonClassifierPassthrough, true
	}
	if provider, ok := s.usageBypassEngaged(ctx, headers, req); ok {
		return provider, reasonUsageBypass, true
	}
	return "", "", false
}

func (s *Service) usageBypassEngaged(ctx context.Context, headers http.Header, req router.Request) (string, bool) {
	if !s.supportsSubscriptionTransport(providers.ProviderAnthropic) && !s.supportsSubscriptionTransport(providers.ProviderOpenAI) {
		return "", false
	}
	cfg, ok := usageBypassFromContext(ctx)
	if !ok || s.credentials.UsageObserver == nil {
		return "", false
	}
	provider, token, covered := subscriptionCoveredTarget(ctx, headers, req)
	if !covered || !s.supportsSubscriptionTransport(provider) {
		return "", false
	}
	if provider == providers.ProviderAnthropic && s.credentials.SubscriptionModels.Denied([]byte(token), req.RequestedModel, s.clock.Now()) {
		return "", false
	}
	snap, observed := s.credentials.UsageObserver.Snapshot(s.credentials.UsageObserver.Key([]byte(token)))
	if !observed {
		return provider, true
	}
	if provider == providers.ProviderAnthropic && claudeSnapshotUnservable(ctx, snap) ||
		provider != providers.ProviderAnthropic && snap.BillableOrExhausted() {
		return "", false
	}
	if billing.SubscriptionOnlyFromContext(ctx) {
		return provider, true
	}
	return provider, overrides.UsageBelowThreshold(cfg.Threshold, max(snap.Primary.UsedPercent, snap.Secondary.UsedPercent))
}

func subscriptionCoveredTarget(ctx context.Context, headers http.Header, req router.Request) (provider, token string, covered bool) {
	codexToken, anthropicToken := credentials.PresentSubscriptionTokens(ctx, headers)
	return overrides.SubscriptionCoveredTarget(req, codexToken, anthropicToken)
}

const topUpURL = "https://app.weaveos.com/organization/settings/weave-router/credits"

func routerNoticeForRequest(ctx context.Context, headers http.Header, source subscriptions.Provider, model, marker string) translate.RouterNotice {
	kind := translate.NoticeModelSelection
	reason, _ := billing.SubscriptionOnlyReasonFromContext(ctx)
	warning := subscriptionFundingWarning{reason: reason, source: source}
	if fundedByCustomerKey(ctx, model) {
		warning = subscriptionFundingWarning{reason: reason, customerKey: true}
	}
	echoed, _ := ctx.Value(subscriptionOnlyWarningsEchoedContextKey{}).(map[subscriptionFundingWarning]bool)
	if text := warning.text(); text != "" && !echoed[warning] {
		kind = translate.NoticeFundingWarning
		marker = text
	} else if nudge, _ := ctx.Value(subscriptionReconnectNudgeContextKey{}).(string); nudge != "" && !reconnectNudgeEchoed(ctx, nudge) {
		kind = translate.NoticeSubscriptionReconnect
		marker = nudge
	}
	return translate.NewRouterNotice(kind, suppressMarkerIfRequested(ctx, headers, marker), model, "")
}

type subscriptionOnlyWarningsEchoedContextKey struct{}

const SubscriptionsDashboardURL = "https://app.weaveos.com/organization/settings/weave-router/subscriptions"

const ownCodexPlanSpentNudge = routingMarkerPrefix +
	"your own ChatGPT (Codex) plan is out of usage for now. Connect or reconnect a Codex seat to keep this on a subscription: " +
	SubscriptionsDashboardURL + "?reconnect=codex\n\n"

const ownClaudePlanSpentNudge = routingMarkerPrefix +
	"your own Claude plan is out of usage for now. Connect or reconnect a Claude seat to keep this on a subscription: " +
	SubscriptionsDashboardURL + "?reconnect=claude\n\n"

var subscriptionReconnectNudges = []string{ownCodexPlanSpentNudge, ownCodexCredentialRejectedNudge, ownClaudePlanSpentNudge, ownClaudeCredentialRejectedNudge}

var oncePerConversationNotices = append(slices.Clone(subscriptionReconnectNudges), pickedModelNoticeAdvice)

type subscriptionReconnectNudgeContextKey struct{}

type subscriptionReconnectNudgesEchoedContextKey struct{}

func withSubscriptionReconnectNudge(ctx context.Context, text string) context.Context {
	return context.WithValue(ctx, subscriptionReconnectNudgeContextKey{}, text)
}

type deferredReconnectNudgeContextKey struct{}

func withDeferredReconnectNudge(ctx context.Context, text string) context.Context {
	return context.WithValue(ctx, deferredReconnectNudgeContextKey{}, text)
}

func reconnectNoticeForAttempt(ctx context.Context, headers http.Header, notice translate.RouterNotice) translate.RouterNotice {
	nudge, _ := ctx.Value(deferredReconnectNudgeContextKey{}).(string)
	if nudge == "" || notice.Kind != translate.NoticeModelSelection || reconnectNudgeEchoed(ctx, nudge) {
		return notice
	}
	if creds := credentials.CredentialsFromContext(ctx); creds != nil && creds.OAuth {
		return notice
	}
	return translate.NewRouterNotice(translate.NoticeSubscriptionReconnect, suppressMarkerIfRequested(ctx, headers, nudge), notice.Model, notice.AttemptID)
}

func reconnectNudgeEchoed(ctx context.Context, text string) bool {
	echoed, _ := ctx.Value(subscriptionReconnectNudgesEchoedContextKey{}).(map[string]bool)
	return echoed[text]
}

func withSubscriptionOnlyWarningEcho(ctx context.Context, body []byte) context.Context {
	texts := make([]string, 0, len(subscriptionFundingWarnings))
	for _, warning := range subscriptionFundingWarnings {
		texts = append(texts, warning.text())
	}
	seen := translate.EchoedInAssistantText(body, texts)
	echoed := make(map[subscriptionFundingWarning]bool, len(subscriptionFundingWarnings))
	prior, _ := ctx.Value(subscriptionOnlyWarningsEchoedContextKey{}).(map[subscriptionFundingWarning]bool)
	for _, warning := range subscriptionFundingWarnings {
		echoed[warning] = seen[warning.text()] || prior[warning]
	}
	ctx = context.WithValue(ctx, subscriptionOnlyWarningsEchoedContextKey{}, echoed)
	nudgesSeen := translate.EchoedInAssistantText(body, oncePerConversationNotices)
	priorNudges, _ := ctx.Value(subscriptionReconnectNudgesEchoedContextKey{}).(map[string]bool)
	nudgesEchoed := make(map[string]bool, len(oncePerConversationNotices))
	for _, nudge := range oncePerConversationNotices {
		nudgesEchoed[nudge] = nudgesSeen[nudge] || priorNudges[nudge]
	}
	return context.WithValue(ctx, subscriptionReconnectNudgesEchoedContextKey{}, nudgesEchoed)
}

var errBypassRetryable = errors.New("usage bypass: retryable error, fall back to routed dispatch")

func (s *Service) bypassToAnthropic(
	ctx context.Context,
	env *translate.RequestEnvelope,
	feats translate.RoutingFeatures,
	stripThinkingHistory bool,
	requestStart time.Time,
	requestID, externalID string,
	turnType turntype.TurnType,
	reason string,
	r *http.Request,
	w http.ResponseWriter,
) error {
	log := observability.FromContext(ctx)
	decision := router.Decision{
		Provider: providers.ProviderAnthropic,
		Model:    feats.Model,
		Reason:   reason,
	}
	if err := credentials.ProductEligibilityRefusal(ctx, entitlement.ModelBoundaryFromContext(ctx), decision.Model); err != nil {
		return err
	}
	setDecisionHeaders(w.Header(), decision)
	setContextEstimateHeaders(w.Header(), env.ContextOverflowTokenEstimate(), max(contextWindowOutputReserve, feats.MaxTokens))
	p, provErr := s.engine.Clients().Upstream(providers.ProviderAnthropic)
	if provErr != nil {
		return provErr
	}
	ctx, telemetryCtx := resolveBypassCredentialsForTelemetry(s, ctx, decision.Provider, decision.Model, r.Header)
	if credentials.ClaudeEnterpriseOnly(ctx) && !credentials.ServedOnSubscription(ctx) {
		return credentials.ClaudeEnterpriseRefusal(ctx)
	}
	outputReserve := max(contextWindowOutputReserve, feats.MaxTokens)
	opts := translate.EmitOptions{
		TargetModel:              decision.Model,
		TargetProvider:           decision.Provider,
		Capabilities:             router.Lookup(decision.Model),
		IncludeStreamUsage:       s.usageRequired(),
		EnableExtendedContext:    shouldEnableExtendedContext(env.FullTokenEstimate(), outputReserve),
		EnableServerSideFallback: s.rescueConfig.AnthropicServerSideFallbackEnabled(ctx),
		StripThinkingHistory:     stripThinkingHistory,
		FastMode:                 fastModeForAttempt(ctx, decision.Model, decision.Provider),
	}
	prep, emitErr := routingpolicy.PrepareAnthropicForTurn(env, r.Header, opts, turnType)
	if emitErr != nil {
		log.Error("Failed to emit Anthropic body on usage-bypass path", "err", emitErr)
		return fmt.Errorf("emit bypass body: %w", emitErr)
	}
	w, flushBuffered := bufferNonStreamBypassResponse(w, env.Stream(), log)
	defer flushBuffered()
	bypassAPIKeyID, _ := ctx.Value(requestcontext.APIKeyIDContextKey{}).(string)
	firstRouted := claimFirstRoutedPrompt(ctx, s, log, bypassAPIKeyID, turnType, env.StructuredJSONOutput())
	respW, firstRoutedDec := wrapFirstRoutedResponseSink(w, translate.FormatAnthropic, env.Stream(), firstRouted, "")
	var streamCost *streamCostWriter
	if env.Stream() {
		streamCost = newStreamCostWriter(respW)
		streamCost.SetCostCalculator(routerCostCalculatorFor(decision.Model, decision.Provider, opts.FastMode), false, func() bool { return translate.AnthropicRequestCacheTTL1h(prep.Body) })
		respW = streamCost
	}
	preludeBuf := newPreludeBuffer(respW)
	notices := &requestNoticeStream{now: s.clock.Now}
	respW, noticeErr := notices.prepare(ctx, preludeBuf, preludeBuf, translate.FormatAnthropic, env.Stream(), withFirstRoutedPromptPrefix(routerNoticeForRequest(ctx, r.Header, subscriptions.ProviderClaude, decision.Model, ""), firstRouted, env.Stream(), false))
	if noticeErr != nil {
		releaseUndeliveredFirstRoutedPrompt(ctx, s, log, bypassAPIKeyID, firstRouted, false)
		return fmt.Errorf("emit bypass funding notice: %w", noticeErr)
	}
	var extractor *telemetry.UsageExtractor
	if s.usageRequired() || streamCost != nil {
		extractor, respW = s.turnTelemetry.newUsageExtractor(respW, decision.Provider)
		extractor.SetRequestCacheTTL1h(func() bool { return translate.AnthropicRequestCacheTTL1h(prep.Body) })
	}
	if streamCost != nil {
		streamCost.source = extractor.UsageFacts
	}
	var terminal *dispatch.StreamTerminalObserver
	if env.Stream() {
		terminal = dispatch.NewStreamTerminalObserver(respW, dispatch.NativeStreamAnthropic)
		respW = terminal
	}
	preludeBuf.Seal()

	proxyStart := s.clock.Now()
	inferenceParentCtx := ctx
	ctx, inferenceSpan := spans.StartInferenceSpan(ctx, decision, clientSessionIDForRequest(ctx, env))
	passiveRefusal := respobserve.NewPassiveRefusalObserver(respW)
	toolNames := translate.NewAnthropicToolNameWriter(passiveRefusal, prep.ResponseToolNames)
	decision, proxyErr := proxyClassifierWithRefusalRescue(ctx, func(d router.Decision, prep providers.PreparedRequest, out http.ResponseWriter) error {
		return p.Proxy(ctx, d, prep, out, r)
	}, decision, prep, newClassifierRefusalRescue(ctx, newClassifierRescuePolicy(ctx, s), turnType, decision, env, r.Header, opts), toolNames)
	proxyErr = finalizeFirstRoutedDecorator(finalizeAfterProxy(proxyErr, toolNames.Finalize), firstRoutedDec)
	releaseUndeliveredFirstRoutedPrompt(ctx, s, log, bypassAPIKeyID, firstRouted, firstRoutedDelivered(env.Stream(), proxyErr, preludeBuf, firstRoutedDec))
	proxyErr, deliveryErr := finalizeBypassStream(proxyErr, terminal)
	spans.FinishInferenceSpan(inferenceSpan, decision, decision.Provider, 0, proxyErr)
	ctx = spans.RestoreParentSpan(ctx, inferenceParentCtx)
	var upstreamErr *providers.UpstreamErrorResponse
	recordSubscriptionModelOutcome(s, ctx, decision.Provider, decision.Model, proxyErr)
	if proxyErr != nil {
		preludeBuf.Discard()
	}
	if env.Stream() && proxyErr != nil && preludeBuf.Committed() {
		proxyErr = emitAnthropicSSEErrorEvent(w, proxyErr)
	} else if !preludeBuf.Committed() && providers.IsRetryable(proxyErr) && credentials.BypassMayReroute(ctx, proxyErr) {
		return errBypassRetryable
	}
	if !credentials.ClaudeEnterpriseOnly(ctx) && !preludeBuf.Committed() && (credentials.AnthropicSubscriptionModelRejected(proxyErr) || credentials.AnthropicSubscriptionThirdPartyRefused(proxyErr)) && s.credentials.AnthropicFallbackKeyAvailable(ctx) &&
		(!billing.SubscriptionOnlyFromContext(ctx) || credentials.LinkedFirst(ctx)) {
		return errBypassRetryable
	}
	if !preludeBuf.Committed() && errors.As(proxyErr, &upstreamErr) {
		flushUpstreamErrorAsAnthropic(w, proxyErr)
		proxyErr = nil
	}
	in, out := extractor.Tokens()
	cacheCreation, cacheRead := extractor.CacheTokens()
	usageMods := extractor.UsageModifiers()
	pricing, _ := servedPricing(decision.Provider, decision.Model, opts.FastMode || extractor.Speed() == catalog.SpeedFast)
	if !env.Stream() && proxyErr == nil {
		setRouterCostHeaders(w.Header(), routerResponseCostFromPricing(pricing, decision.Provider, in, out, cacheCreation, cacheRead, usageMods))
	}
	inputCost := catalog.EffectiveInputCost(in, cacheCreation, cacheRead, pricing, decision.Provider, usageMods)
	outputCost := catalog.EffectiveOutputCost(catalog.PromptTokens(in, cacheCreation, cacheRead, decision.Provider), out, pricing, usageMods)
	clientID := requestcontext.ClientIdentityFrom(ctx)
	stopReason := passiveRefusal.StopReason(extractor)
	outcomeErr := proxyErr
	if upstreamErr != nil {
		outcomeErr = upstreamErr
	}
	bypassBuilder := telemetry.NewAttrBuilder(18).
		String("request_id", requestID).String("external_id", externalID).String("router_user_id", auth.UserIDFrom(ctx)).
		String("client.app", clientID.TelemetryClientApp()).String("client.session_id", clientID.SessionID).
		String("requested.model", feats.Model).
		String("decision.model", decision.Model).
		String("decision.provider", decision.Provider).
		String("decision.reason", decision.Reason).
		String("upstream.stop_reason", stopReason).Bool("upstream.refusal", passiveRefusal.Scan.Refused).String("upstream.refusal_category", passiveRefusal.Scan.Category).
		Bool("cost.subscription_served", proxyErr == nil && upstreamErr == nil && s.costNeutralSubscriptionServed(ctx)).
		Int64("usage.input_tokens", int64(in)).
		Int64("usage.output_tokens", int64(out)).
		Int64("usage.cache_creation_input_tokens", int64(cacheCreation)).
		Int64("usage.cache_read_input_tokens", int64(cacheRead)).
		Int64("usage.cache_creation_1h_input_tokens", int64(usageMods.CacheCreation1h)).
		String("usage.speed", string(extractor.Speed())).
		String("usage.inference_geo", string(extractor.InferenceGeo())).
		Float64("cost.requested_input_usd", inputCost).
		Float64("cost.requested_output_usd", outputCost).
		Float64("cost.actual_input_usd", inputCost).
		Float64("cost.actual_output_usd", outputCost).Int64("upstream.status_code", int64(upstreamStatus(outcomeErr)))
	s.applySubscriptionSpanTelemetry(telemetryCtx, bypassBuilder, feats.Model, decision.Model)
	telemetry.Record(ctx, telemetry.Span{
		Name:  "router.usage_bypass",
		Start: requestStart,
		End:   s.clock.Now(),
		Attrs: bypassBuilder.Build(),
	})
	telemetry.Flush(ctx)

	if installationID := requestcontext.InstallationIDFromContext(ctx); installationID != uuid.Nil {
		userPrompt := env.EndsWithUserPrompt()
		credentialKeyPrefix, credentialKeySuffix, credSource := s.credentialKeyParts(ctx)
		s.markServedExternalKeyUsed(ctx, outcomeErr)
		sessionKey := deriveSessionKeyForRequest(ctx, env, requestcontext.APIKeyIDFromContext(ctx))
		telemetryParams := turnrecord.InsertTelemetryParams{
			InstallationID:         installationID.String(),
			APIKeyID:               requestcontext.APIKeyIDFromContext(ctx),
			RequestID:              requestID,
			SpanType:               "router.upstream",
			TraceID:                requestID,
			Timestamp:              requestStart,
			RequestedModel:         feats.Model,
			DecisionModel:          decision.Model,
			DecisionProvider:       decision.Provider,
			DecisionReason:         telemetryDecisionReason(ctx, decision.Reason),
			RequestedAllowedModels: requestedAllowedModelsForTelemetry(ctx),
			EstimatedInputTokens:   int32(feats.Tokens),
			ContextSnapshot:        contextSnapshotJSON(w.Header(), requestID, feats.Model, requestStart, s.clock.Now()),
			InputTokens:            int32(in),
			OutputTokens:           int32(out),
			RequestedInputCostUSD:  inputCost,
			RequestedOutputCostUSD: outputCost,
			ActualInputCostUSD:     inputCost,
			ActualOutputCostUSD:    outputCost,
			UpstreamLatencyMs:      s.clock.Now().Sub(proxyStart).Milliseconds(),
			TotalLatencyMs:         s.clock.Now().Sub(requestStart).Milliseconds(),
			UpstreamStatusCode:     int32(upstreamStatus(outcomeErr)),
			UpstreamFinishReason:   stringPtrOrEmpty(stopReason),
			StopReason:             stringPtrOrEmpty(stopReason),
			ErrorClass:             classifyTurnError(outcomeErr, stopReason, 0),
			FailureOwner:           turnFailureOwnerFor(ctx, outcomeErr, classifyTurnError(outcomeErr, stopReason, 0)),
			UserPrompt:             &userPrompt,
			LatestToolCallCounts:   latestToolCallCountsJSON(env),
			SessionKey:             sessionKey[:],
			CaptureMode:            s.effectiveCaptureMode(ctx).String(),
			TurnType:               string(turnType),
			CacheCreationTokens:    cacheTokenPtr(cacheCreation),
			CacheCreation1hTokens:  cacheCreation1hPtr(cacheCreation, usageMods.CacheCreation1h),
			CacheReadTokens:        cacheTokenPtr(cacheRead),
			Speed:                  string(extractor.Speed()),
			InferenceGeo:           string(extractor.InferenceGeo()),
			ReasoningTokens:        cacheTokenPtr(extractor.ReasoningTokens()),
			DeviceID:               clientID.DeviceID,
			SessionID:              clientID.SessionID,
			RouterUserID:           auth.UserIDFrom(ctx),
			ClientApp:              clientID.TelemetryClientApp(),
			CredentialKeyPrefix:    credentialKeyPrefix,
			CredentialKeySuffix:    credentialKeySuffix,
			CredentialSource:       credSource,
			UnifiedLimitHeaders:    credentials.UnifiedLimitHeadersJSON(ctx),
			CodexLimitHeaders:      credentials.CodexLimitHeadersJSON(ctx),
		}
		applyBlindExperimentTelemetry(ctx, &telemetryParams, &routingpolicy.TurnRoute{Decision: decision, UsageBypass: true})
		applyPolicyPinTelemetry(ctx, &telemetryParams, nil)
		applySubscriberTelemetry(ctx, &telemetryParams)
		applyAgreementShadowTelemetry(s.strategyPorts, ctx, &telemetryParams, routingpolicy.TurnRoute{UsageBypass: true})
		s.fireTelemetry(ctx, telemetryParams)
	}

	servedCredentialSource, servedSubscriptionTier := s.servedCredentialLogValues(ctx)
	log.Info("ProxyMessages usage-bypass complete",
		"request_id", requestID,
		"external_id", externalID,
		"requested_model", feats.Model,
		"decision_model", decision.Model,
		"proxy_ms", s.clock.Now().Sub(proxyStart).Milliseconds(),
		"total_ms", s.clock.Now().Sub(requestStart).Milliseconds(),
		"proxy_err", proxyErr,
		"stream_tail_delivery_err", deliveryErr,
		"resp_stop_reason", stopReason, "resp_refusal", passiveRefusal.Scan.Refused, "resp_refusal_category", passiveRefusal.Scan.Category,
		"credential_source", servedCredentialSource,
		"subscription_tier", servedSubscriptionTier,
	)
	return bypassDeliveryResult(proxyErr, deliveryErr)
}

func finalizeBypassStream(proxyErr error, terminal *dispatch.StreamTerminalObserver) (streamErr, deliveryErr error) {
	if proxyErr != nil || terminal == nil {
		return proxyErr, nil
	}
	return terminal.FinalizeWithDeliveryOutcome()
}

func bypassDeliveryResult(proxyErr, deliveryErr error) error {
	if deliveryErr != nil {
		return fmt.Errorf("deliver final SSE boundary: %w", deliveryErr)
	}
	return proxyErr
}
