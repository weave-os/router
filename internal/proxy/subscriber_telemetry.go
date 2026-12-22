package proxy

import (
	"context"
	"crypto/subtle"

	"weave-os/router/internal/billing"
	"weave-os/router/internal/credentials"
	"weave-os/router/internal/flags"
	"weave-os/router/internal/observability"
	"weave-os/router/internal/providers"
	"weave-os/router/internal/requestcontext"
	"weave-os/router/internal/router"
	"weave-os/router/internal/router/catalog"
	"weave-os/router/internal/subscriptions/entitlement"
	"weave-os/router/internal/telemetry"
	"weave-os/router/internal/telemetry/turnrecord"
)

func applyServingTelemetry(ctx context.Context, telemetry *turnrecord.InsertTelemetryParams) {
	identity, ok := requestcontext.ServingIdentityFromContext(ctx)
	if !ok {
		return
	}
	telemetry.ServingTarget = identity.Target
	telemetry.ServingProfileID = identity.ProfileKey
	telemetry.ServingProfileVersion = identity.ProfileRevision
	telemetry.ServingReleaseID = identity.ReleaseID
	telemetry.ServingBindingID = identity.BindingID
	servedPolicySHA256 := telemetry.ServingRecipe.PolicySHA256
	telemetry.ServingRecipe.ServingRecipe = identity.Recipe
	if servedPolicySHA256 != "" {
		telemetry.ServingRecipe.PolicySHA256 = servedPolicySHA256
	}
	telemetry.ServingRecipe.EffectiveStrategy = telemetry.Strategy
	if telemetry.ServingRecipe.EffectiveStrategy == "" {
		telemetry.ServingRecipe.EffectiveStrategy = string(router.StrategySelectionFromContext(ctx).Effective())
	}
	if overrides, found := flags.StoredOverridesFromContext(ctx); found {
		digest, err := overrides.Digest()
		if err != nil {
			observability.FromContext(ctx).Error("Failed to digest flag overrides for turn telemetry", "err", err)
		}
		telemetry.ServingRecipe.FlagOverridesSHA256 = digest
	}
}

func applySubscriberTelemetry(ctx context.Context, telemetry *turnrecord.InsertTelemetryParams) {
	applyServingTelemetry(ctx, telemetry)
	applySubscriptionWinnerTelemetry(ctx, telemetry)
	plan, hasPlan := entitlement.ProductScopeFromContext(ctx)
	coverage, hasCoverage := entitlement.CoverageFromContext(ctx)
	if !hasPlan && !hasCoverage && !billing.HasOverrideFromContext(ctx) {
		return
	}
	if hasPlan {
		telemetry.SubscriberPlan = string(plan)
	}
	if hasCoverage {
		if telemetry.SubscriberPlan == "" {
			telemetry.SubscriberPlan = string(coverage.Plan)
		}
		version := coverage.EntitlementVersion
		telemetry.EntitlementVersion = &version
	}
	source := telemetryCapacitySource(ctx, telemetry.CredentialSource)
	if source == "" || !subscriberUsageObserved(telemetry) {
		return
	}
	telemetry.CapacitySource = string(source)
	retail := catalog.USDToMicros(telemetry.ActualInputCostUSD + telemetry.ActualOutputCostUSD)
	telemetry.RetailUsageMicros = &retail
	switch source {
	case entitlement.CapacitySourceIncludedRouter:
		telemetry.IncludedUsageMicros = &retail
	case entitlement.CapacitySourceLinkedClaude, entitlement.CapacitySourceLinkedCodex:
		telemetry.LinkedUsageMicros = &retail
	case entitlement.CapacitySourcePrepaid:
		telemetry.PrepaidUsageMicros = &retail
	case entitlement.CapacitySourceBillingOverride:
	}
}

type billingDebitResult struct {
	attempted        bool
	billed           bool
	allowanceSettled bool
}

type subscriberSettlementState struct {
	includedFailed bool
	billing        billingDebitResult
}

func captureSubscriberSettlementState(ctx context.Context) subscriberSettlementState {
	return subscriberSettlementState{
		includedFailed: entitlement.SettlementFailed(ctx),
	}
}

func markSubscriberTelemetryUnsettled(telemetry *turnrecord.InsertTelemetryParams) {
	switch entitlement.CapacitySource(telemetry.CapacitySource) {
	case entitlement.CapacitySourceIncludedRouter, entitlement.CapacitySourcePrepaid:
		failed := true
		telemetry.SettlementFailed = &failed
	case entitlement.CapacitySourceLinkedClaude, entitlement.CapacitySourceLinkedCodex, entitlement.CapacitySourceBillingOverride:
	}
}

func applySubscriberSettlementTelemetry(state subscriberSettlementState, telemetry *turnrecord.InsertTelemetryParams) {
	switch entitlement.CapacitySource(telemetry.CapacitySource) {
	case entitlement.CapacitySourceIncludedRouter:
		failed := state.includedFailed
		telemetry.SettlementFailed = &failed
	case entitlement.CapacitySourceLinkedClaude, entitlement.CapacitySourceLinkedCodex, entitlement.CapacitySourceBillingOverride:
	}
}

func telemetryCapacitySource(ctx context.Context, credentialSource string) entitlement.CapacitySource {
	if billing.HasOverrideFromContext(ctx) {
		return entitlement.CapacitySourceBillingOverride
	}
	switch credentialSource {
	case requestcontext.SourceSubscription, requestcontext.SourceSubscriptionOverage:
		return entitlement.CapacitySourceLinkedClaude
	case requestcontext.SourceCodexSubscription:
		return entitlement.CapacitySourceLinkedCodex
	case requestcontext.SourceBYOK, requestcontext.SourceGoogleSubscription:
		return ""
	}
	if _, ok := entitlement.CoverageFromContext(ctx); ok {
		return entitlement.CapacitySourceIncludedRouter
	}
	return ""
}

func subscriberUsageObserved(telemetry *turnrecord.InsertTelemetryParams) bool {
	return telemetry.InputTokens != 0 ||
		telemetry.OutputTokens != 0 ||
		telemetry.CacheCreationTokens != nil ||
		telemetry.CacheReadTokens != nil
}

func canonicalTelemetryModelFamily(model string) string {
	canonical, known := catalog.ByID(model)
	if !known {
		return ""
	}
	family, _, versioned := catalog.FamilyAndVersion(canonical.ID)
	if versioned {
		return family
	}
	return canonical.ID
}

func applySubscriptionWinnerTelemetry(ctx context.Context, telemetry *turnrecord.InsertTelemetryParams) {
	telemetry.FinalModelFamily = canonicalTelemetryModelFamily(telemetry.DecisionModel)
	telemetry.IntendedModelFamily = canonicalTelemetryModelFamily(telemetry.RequestedModel)
	winningUsage, _ := ctx.Value(credentials.ManagedSubscriptionUsageContextKey{}).(*credentials.ManagedSubscriptionUsage)
	if winningUsage == nil {
		return
	}
	if winningUsage.IntendedModel != "" {
		telemetry.IntendedModelFamily = canonicalTelemetryModelFamily(winningUsage.IntendedModel)
	}
	if !winningUsage.Served || winningUsage.OverageInUse {
		return
	}
	telemetry.SubscriptionAccountID = winningUsage.SubscriptionAccountID
	telemetry.SubscriptionOwnerID = winningUsage.SubscriptionOwnerID
	telemetry.SubscriptionTier = winningUsage.SubscriptionTier
}

func (s *Service) applySubscriptionSpanTelemetry(ctx context.Context, attrs *telemetry.AttrBuilder, requestedModel, selectedModel string) {
	if keyID := requestcontext.APIKeyIDFromContext(ctx); keyID != "" {
		attrs.String("api_key_id", keyID)
	}
	_, _, source := s.credentialKeyParts(ctx)
	if source != "" {
		attrs.String("credential.source", source)
	}
	if source == requestcontext.SourceSubscription || source == requestcontext.SourceSubscriptionOverage {
		if creds := credentials.CredentialsFromContext(ctx); creds != nil && creds.OAuth && servedClaudeSubscriptionPlan(ctx, creds) == providers.SubscriptionPlanEnterprise {
			attrs.Bool("subscription.claude_enterprise", true)
		}
	}
	telemetry := turnrecord.InsertTelemetryParams{RequestedModel: requestedModel, DecisionModel: selectedModel}
	applySubscriptionWinnerTelemetry(ctx, &telemetry)
	if telemetry.SubscriptionAccountID != "" {
		attrs.String("subscription.account_id", telemetry.SubscriptionAccountID).
			String("subscription.owner_id", telemetry.SubscriptionOwnerID).
			String("subscription.tier", string(telemetry.SubscriptionTier))
	}
	if telemetry.IntendedModelFamily != "" {
		attrs.String("model.intended_family", telemetry.IntendedModelFamily)
	}
	if telemetry.FinalModelFamily != "" {
		attrs.String("model.final_family", telemetry.FinalModelFamily)
	}
}

func servedClaudeSubscriptionPlan(ctx context.Context, creds *requestcontext.Credentials) providers.SubscriptionPlan {
	if creds.SubscriptionPlan != "" {
		return creds.SubscriptionPlan
	}
	usage, _ := ctx.Value(credentials.ManagedSubscriptionUsageContextKey{}).(*credentials.ManagedSubscriptionUsage)
	if usage == nil || usage.Finished || usage.AttemptedClaudeCredentials == nil || subtle.ConstantTimeCompare(usage.AttemptedClaudeCredentials.APIKey, creds.APIKey) != 1 {
		return ""
	}
	return usage.AttemptedClaudeCredentials.SubscriptionPlan
}

func applySubscriptionDecisionSpanTelemetry(ctx context.Context, attrs *telemetry.AttrBuilder, requestedModel, selectedModel string) {
	if keyID := requestcontext.APIKeyIDFromContext(ctx); keyID != "" {
		attrs.String("api_key_id", keyID)
	}
	intendedModel := requestedModel
	if canonicalTelemetryModelFamily(intendedModel) == "" {
		intendedModel = selectedModel
	}
	if family := canonicalTelemetryModelFamily(intendedModel); family != "" {
		attrs.String("model.intended_family", family)
	}
}

func (s *Service) servedCredentialLogValues(ctx context.Context) (source, tier string) {
	_, _, source = s.credentialKeyParts(ctx)
	var telemetry turnrecord.InsertTelemetryParams
	applySubscriptionWinnerTelemetry(ctx, &telemetry)
	return source, string(telemetry.SubscriptionTier)
}
