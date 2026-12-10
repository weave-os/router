package proxy

import (
	"cmp"
	"context"
	"errors"
	"net/http"
	"strings"

	"github.com/tidwall/gjson"

	"weave-os/router/internal/billing"
	"weave-os/router/internal/credentials"
	"weave-os/router/internal/dispatch"
	"weave-os/router/internal/inference"
	"weave-os/router/internal/providers"
	"weave-os/router/internal/router"
	"weave-os/router/internal/router/candidates"
	"weave-os/router/internal/router/eligibility"
	"weave-os/router/internal/router/policy"
	"weave-os/router/internal/subscriptions/entitlement"
	"weave-os/router/internal/translate"
)

func fallbackFor(s *Service) dispatch.Fallback {
	return dispatch.Fallback{
		Coverage:    subscriptionCoverage{s},
		Lanes:       subscriptionLanes{s},
		Accounts:    subscriptionAccountPool{s: s},
		Credentials: rescueCredentialPort{s},
		Bindings:    rescueRoutingPort{s},
		Diagnostics: fallbackDiagnostics{s},
		Plans:       s.engine.ResolvePlans,
		Executor:    func() (*dispatch.Executor, error) { return s.engine.ResolveExecutor(s.clock) },
		Now:         s.clock.Now,
	}
}

type subscriptionCoverage struct{ s *Service }

var _ dispatch.SubscriptionCoverage = subscriptionCoverage{}

func (c subscriptionCoverage) Begin(ctx context.Context, in dispatch.FailoverInputs) context.Context {
	ctx = credentials.WithClaudeEnterpriseTurn(ctx, in.InitialDecision)
	ctx = credentials.WithClientAppRefusalPaidFallback(ctx, in.InitialDecision)
	return c.s.withSubscriptionFundingAuthorization(ctx, in.SubscriptionStateHeaders)
}

func (subscriptionCoverage) StateModelsEnabled(ctx context.Context) bool {
	return subscriptionStateModelsEnabled(ctx)
}

func (subscriptionCoverage) CoversWhenInactive(ctx context.Context, model string) bool {
	_, allowed := candidates.ModelSet(installationSubscriptionModelsWhenInactiveFromContext(ctx))[model]
	return allowed
}

func (subscriptionCoverage) OverflowEnabled(ctx context.Context) bool {
	return openRouterOverflowEnabled(ctx)
}

func (subscriptionCoverage) AttemptOnly(ctx context.Context) bool {
	return credentials.SubscriptionAttemptOnly(ctx)
}

func (subscriptionCoverage) APIOnly(ctx context.Context) bool {
	return credentials.SubscriptionAPIOnly(ctx)
}

func (subscriptionCoverage) WithAttempt(ctx context.Context) context.Context {
	return withSubscriptionAttempt(ctx)
}

func (subscriptionCoverage) WithAPIOnly(ctx context.Context) context.Context {
	return credentials.WithSuppressedClaudeSubscription(credentials.WithSuppressedCodexSubscription(context.WithValue(ctx, credentials.SubscriptionAPIOnlyKey{}, true)))
}

func (subscriptionCoverage) PaidFallbackForbidden(ctx context.Context) bool {
	return paidFallbackForbidden(ctx)
}

func (subscriptionCoverage) RotationBudgetSpent(ctx context.Context) bool {
	_, budget := credentials.WithSubscriptionAdmissionBudget(ctx)
	return budget.Remaining <= 0
}

func (subscriptionCoverage) NoteIntendedModel(ctx context.Context, model string) {
	if usage := managedSubscriptionUsageOf(ctx); usage != nil {
		usage.IntendedModel = model
	}
}

func (subscriptionCoverage) EligibilityRefusal(ctx context.Context, model string) error {
	return credentials.ProductEligibilityRefusal(ctx, entitlement.ModelBoundaryFromContext(ctx), model)
}

func (subscriptionCoverage) PoolExhausted(ctx context.Context) error {
	return credentials.SubscriptionPoolExhausted(ctx)
}

func (subscriptionCoverage) MayTryAlternative(ctx context.Context, target router.Decision, err error) bool {
	return mayTrySubscriptionAlternative(ctx, target, err)
}

func mayTrySubscriptionAlternative(ctx context.Context, target router.Decision, err error) bool {
	if err == nil || nonAlternativeError(err) {
		return false
	}
	var abort dispatch.Abort
	if errors.As(err, &abort) {
		return subscriptionAlternativePoolError(ctx, target, abort.Err)
	}
	if subscriptionAlternativePoolError(ctx, target, err) {
		return true
	}
	return providers.IsRetryable(err) ||
		providers.IsUpstreamModelNotFound(err) ||
		providers.IsUpstreamProviderBillingBlocked(err)
}

func nonAlternativeError(err error) bool {
	return isContextOverflow(err) ||
		policy.IsPolicyRejection(err) ||
		errors.Is(err, eligibility.ErrModelIneligible) ||
		errors.Is(err, credentials.ErrClaudeEnterpriseSubscriptionUnavailable) ||
		errors.Is(err, credentials.ErrSubscriptionClientAppRefused) ||
		errors.Is(err, credentials.ErrWeaveCreditsDisabled) ||
		errors.Is(err, dispatch.ErrAuthorizationDenied) ||
		errors.Is(err, dispatch.ErrDispatchWithoutPurpose) ||
		errors.Is(err, dispatch.ErrTargetMismatch) ||
		errors.Is(err, dispatch.ErrProviderNotConfigured) ||
		errors.Is(err, ErrProviderNotConfigured) ||
		errors.Is(err, providers.ErrNotImplemented) ||
		errors.Is(err, billing.ErrUserMonthlySpendLimitReached) ||
		errors.Is(err, billing.ErrSpendLimitCheckUnavailable) ||
		translate.IsIntrinsicallyIncompatible(err)
}

func subscriptionAlternativePoolError(ctx context.Context, target router.Decision, err error) bool {
	if errors.Is(err, credentials.ErrSubscriptionClientAppRefused) {
		return false
	}
	return credentials.IsSubscriptionPoolError(err) ||
		credentials.SubscriptionLaneRefused(err) ||
		codexSubscriptionModelRejected(target, err) ||
		anthropicSubscriptionModelRejected(target, err) ||
		codexOAuthAlternativeRejected(ctx, target, err) ||
		anthropicOAuthAlternativeRejected(ctx, target, err) ||
		anthropicClientAppRefusalContinuable(ctx, target, err)
}

func codexSubscriptionModelRejected(target router.Decision, err error) bool {
	return target.Provider == providers.ProviderOpenAI && credentials.CodexSubscriptionModelRejected(err)
}

func anthropicSubscriptionModelRejected(target router.Decision, err error) bool {
	return target.Provider == providers.ProviderAnthropic && credentials.AnthropicSubscriptionModelRejected(err)
}

func codexOAuthAlternativeRejected(ctx context.Context, target router.Decision, err error) bool {
	if !codexSubscriptionAttempt(ctx, target) {
		return false
	}
	return isExplicitCodexOAuthRejection(err)
}

func codexSubscriptionAttempt(ctx context.Context, target router.Decision) bool {
	if target.Provider != providers.ProviderOpenAI || credentials.SubscriptionAPIOnly(ctx) {
		return false
	}
	if credentials.ServedOnCodexSubscription(ctx) {
		return true
	}
	if creds := credentials.CredentialsFromContext(ctx); creds != nil && !creds.OAuth {
		return false
	}
	return credentials.ManagedSubscriptionCanServe(ctx, target.Provider, target.Model)
}

func isExplicitCodexOAuthRejection(err error) bool {
	var buffered *providers.UpstreamErrorResponse
	if !errors.As(err, &buffered) {
		return false
	}
	if buffered.Status != http.StatusUnauthorized && buffered.Status != http.StatusForbidden {
		return false
	}
	if !gjson.ValidBytes(buffered.Body) {
		return false
	}
	if gjson.GetBytes(buffered.Body, "error.type").String() == "authentication_error" {
		return true
	}
	code := cmp.Or(
		gjson.GetBytes(buffered.Body, "error.code").String(),
		gjson.GetBytes(buffered.Body, "detail.code").String(),
	)
	switch code {
	case "token_revoked", "token_expired", "token_invalidated", "invalid_token", "invalid_api_key", "account_deactivated", "deactivated_workspace":
		return true
	}
	return false
}

func anthropicOAuthAlternativeRejected(ctx context.Context, target router.Decision, err error) bool {
	return anthropicSubscriptionAttempt(ctx, target) && credentials.AnthropicOAuthCredentialRejected(err)
}

func anthropicSubscriptionAttempt(ctx context.Context, target router.Decision) bool {
	if target.Provider != providers.ProviderAnthropic || credentials.SubscriptionAPIOnly(ctx) {
		return false
	}
	if creds := credentials.CredentialsFromContext(ctx); creds != nil {
		return creds.OAuth
	}
	return credentials.ManagedSubscriptionCanServe(ctx, target.Provider, target.Model)
}

func anthropicClientAppRefusalContinuable(ctx context.Context, target router.Decision, err error) bool {
	if target.Provider != providers.ProviderAnthropic || !credentials.AnthropicClientAppRefused(ctx, err) {
		return false
	}
	if !strings.HasPrefix(target.Reason, router.ReasonUserForceModel) {
		return true
	}
	return !credentials.ForcedClaudeClientAppRefused(ctx, target, nil) &&
		credentials.ClientAppRefusalPaidFallback(ctx)
}

type subscriptionLanes struct{ s *Service }

var _ dispatch.SubscriptionLanes = subscriptionLanes{}

func (l subscriptionLanes) ServeStateModels(ctx context.Context, in dispatch.FailoverInputs) (int, error) {
	return l.s.dispatchSubscriptionStateModels(ctx, in)
}

func (l subscriptionLanes) WithOverflowTarget(ctx context.Context, in dispatch.FailoverInputs) (context.Context, dispatch.FailoverInputs, error) {
	return l.s.withOpenRouterOverflowTarget(ctx, in)
}

var _ dispatch.FallbackCredentials = rescueCredentialPort{}

func (rescueCredentialPort) ClearCredentials(ctx context.Context) context.Context {
	return credentials.ClearCredentials(ctx)
}

func (rescueCredentialPort) InjectCredentials(ctx context.Context, provider, model string) context.Context {
	return credentials.ResolveAndInjectCredentials(ctx, provider, model, http.Header{})
}

type fallbackDiagnostics struct{ s *Service }

var _ dispatch.FallbackDiagnostics = fallbackDiagnostics{}

func (fallbackDiagnostics) Trace(ctx context.Context) *dispatch.AttemptTrace {
	return attemptTraceFromContext(ctx)
}

func (fallbackDiagnostics) Describe(ctx context.Context, trace *dispatch.AttemptTrace, attempt dispatch.Attempt, err error) inference.AttemptDiagnosis {
	return describeAttempt(ctx, trace, attempt, err)
}

func (fallbackDiagnostics) AttributeAbort(trace *dispatch.AttemptTrace, err error) error {
	return attributeCodexUsageLimitAbort(trace, err)
}

func (fallbackDiagnostics) AttributeTerminal(trace *dispatch.AttemptTrace, err error) error {
	return attributeTerminalError(trace, err)
}

func (d fallbackDiagnostics) RecordOverloadOutcome(ctx context.Context, model, provider string, committed bool, err error) {
	d.s.throttling.Overload.RecordOutcome(ctx, overloadOrg(ctx), model, provider, committed, err)
}
