package credentials

import (
	"context"
	"fmt"
	"net/http"

	"weave-os/router/internal/billing"
	"weave-os/router/internal/providers"
	"weave-os/router/internal/requestcontext"
	"weave-os/router/internal/subscriptions"
	"weave-os/router/internal/subscriptions/entitlement"
)

type MissingSubscriberAllowanceError struct {
	Plan entitlement.Plan
}

func (e *MissingSubscriberAllowanceError) Error() string {
	return fmt.Sprintf("shared router key on the %s plan has no resolved member identity", e.Plan)
}

func (e *MissingSubscriberAllowanceError) Unwrap() error {
	return ErrWeaveCreditsDisabled
}

func (e *MissingSubscriberAllowanceError) UserMessage() string {
	plan := string(e.Plan)
	switch e.Plan {
	case entitlement.PlanMax:
		plan = "Max"
	case entitlement.PlanBoost:
		plan = "Boost"
	}
	return fmt.Sprintf("Your organization's Weave Router %s plan serves requests through a subscribed member's included allowance. Send X-Weave-User-Email with the email of a subscribed member, or use a personal router key.", plan)
}

func MissingCallerSubscriberPlan(ctx context.Context) (entitlement.Plan, bool) {
	plan, scoped := entitlement.ProductScopeFromContext(ctx)
	if !scoped || !plan.Valid() {
		return "", false
	}
	subscriberID, resolved := entitlement.CallerSubscriberFromContext(ctx)
	if !resolved || subscriberID.Valid() {
		return "", false
	}
	return plan, true
}

func SubscriptionServableProviders(ctx context.Context, headers http.Header) map[string]struct{} {
	codex, anthropic := PresentSubscriptionTokens(ctx, headers)
	out := make(map[string]struct{}, 2)
	if codex != "" || ManagedSubscriptionEnrolled(ctx, subscriptions.ProviderCodex) {
		out[providers.ProviderOpenAI] = struct{}{}
	}
	if anthropic != "" || ManagedSubscriptionEnrolled(ctx, subscriptions.ProviderClaude) {
		out[providers.ProviderAnthropic] = struct{}{}
	}
	if requestcontext.CloudCodeSubscriptionCreds(headers) != nil {
		out[providers.ProviderGoogle] = struct{}{}
	}
	return out
}

const ForcedModelUnfundedReason = "Weave credits are turned off for your organization, and none of your plans or provider API keys can serve the forced model"

type weaveCreditsFundedKey struct{}

func WithWeaveCreditsFunding(ctx context.Context, headers http.Header) context.Context {
	if !billing.WeaveCreditsDeniedFromContext(ctx) {
		return ctx
	}
	return context.WithValue(ctx, weaveCreditsFundedKey{}, CustomerFundedProviders(ctx, headers))
}

func CustomerFundedProviders(ctx context.Context, headers http.Header) map[string]struct{} {
	funded := SubscriptionServableProviders(ctx, headers)
	for provider := range BuildCredentialsMap(ExternalKeysFromContext(ctx)) {
		if UsableBYOK(ctx, provider) != nil {
			funded[provider] = struct{}{}
		}
	}
	return funded
}

func WeaveCreditsFundedProviders(ctx context.Context) (funded map[string]struct{}, ok bool) {
	funded, ok = ctx.Value(weaveCreditsFundedKey{}).(map[string]struct{})
	return funded, ok
}

func WeaveCreditsCannotFund(ctx context.Context, provider string) bool {
	funded, denied := WeaveCreditsFundedProviders(ctx)
	if !denied {
		return false
	}
	_, ok := funded[provider]
	return !ok
}

func WeaveCreditsRefusal(ctx context.Context) error {
	if window, spent := entitlement.SpentWindowFromContext(ctx); spent {
		return &IncludedAllowanceSpentError{Window: window, OrgGate: ErrWeaveCreditsDisabled}
	}
	if plan, missingSubscriber := MissingCallerSubscriberPlan(ctx); missingSubscriber {
		return &MissingSubscriberAllowanceError{Plan: plan}
	}
	return ErrWeaveCreditsDisabled
}

func ApplyWeaveCreditsPolicy(ctx context.Context, enabled map[string]struct{}) (map[string]struct{}, error) {
	funded, ok := WeaveCreditsFundedProviders(ctx)
	if !ok {
		return enabled, nil
	}
	out := make(map[string]struct{}, len(funded))
	for provider := range enabled {
		if _, ok := funded[provider]; ok {
			out[provider] = struct{}{}
		}
	}
	if len(out) == 0 {
		return nil, WeaveCreditsRefusal(ctx)
	}
	return out, nil
}

func UsableBYOK(ctx context.Context, provider string) *requestcontext.Credentials {
	creds := BuildCredentialsMap(ExternalKeysFromContext(ctx))[provider]
	if creds == nil || creds.CredentialError != nil || len(creds.APIKey) == 0 {
		return nil
	}
	return creds
}

func ServedOnCustomerKey(ctx context.Context) bool {
	return CustomerKeyFunded(CredentialsFromContext(ctx))
}

func WithPaidFallbackCredentials(ctx context.Context, provider string) context.Context {
	if billing.WeaveCreditsDeniedFromContext(ctx) || provider == providers.ProviderAnthropic && ClaudeEnterpriseCapRescue(ctx) {
		if byok := UsableBYOK(ctx, provider); byok != nil {
			return context.WithValue(ctx, requestcontext.CredentialsContextKey{}, byok)
		}
	}
	return ClearCredentials(ctx)
}
