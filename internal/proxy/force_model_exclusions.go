package proxy

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"

	"weave-os/router/internal/conversation"
	"weave-os/router/internal/credentials"
	"weave-os/router/internal/router/candidates"
	"weave-os/router/internal/router/catalog"
)

var ErrForcedModelExcluded = errors.New("forced model is excluded")

type ForcedModelExcludedError struct {
	Model           string
	Reason          string
	Cause           conversation.ForceRefusalCause
	CreditsDisabled bool
	FundingError    error
}

func (e *ForcedModelExcludedError) Error() string { return e.Reason }

func (e *ForcedModelExcludedError) Unwrap() []error {
	if e.CreditsDisabled {
		fundingErr := e.FundingError
		if fundingErr == nil {
			fundingErr = credentials.ErrWeaveCreditsDisabled
		}
		return []error{ErrForcedModelExcluded, fundingErr}
	}
	return []error{ErrForcedModelExcluded}
}

func forcedModelExcluded(model, reason string) *ForcedModelExcludedError {
	return &ForcedModelExcludedError{Model: model, Reason: reason}
}

func forcedModelRefused(cause conversation.ForceRefusalCause, model, reason string) *ForcedModelExcludedError {
	return &ForcedModelExcludedError{Model: model, Reason: reason, Cause: cause}
}

func (s *Service) forcedModelBinding(ctx context.Context, model, provider string) (string, *ForcedModelExcludedError) {
	if !callerAllowsModel(ctx, model) {
		return "", forcedModelRefused(conversation.RefusedByRequestList, model, fmt.Sprintf("%s is not in this request's x-weave-allowed-models list", model))
	}
	gateways := s.gatewayProvidersForRequest(ctx)
	if len(gateways) == 0 && !modelPermittedByAllowlist(ctx, model) {
		return "", forcedModelRefused(conversation.RefusedByOrgList, model, fmt.Sprintf("%s is not on this organization's allowed-model list", model))
	}
	if _, drop := s.forcePolicyExcludedModels(ctx)[model]; drop {
		return "", forcedModelExcluded(model, fmt.Sprintf("%s is excluded on this installation", model))
	}
	if len(gateways) > 0 {
		return gatewayForcedBinding(model, gateways, s.customBindingsForRequest(ctx))
	}
	excluded := s.credentials.PolicyExcludedProviders(installationExcludedProvidersFromContext(ctx))
	bindings := s.servableBindings(ctx, model, provider)
	if funded, denied := credentials.WeaveCreditsFundedProviders(ctx); denied {
		bindings = slices.DeleteFunc(slices.Clone(bindings), func(b string) bool {
			_, ok := funded[b]
			return !ok
		})
		if len(bindings) == 0 {
			return "", &ForcedModelExcludedError{Model: model, Reason: credentials.ForcedModelUnfundedReason, CreditsDisabled: true, FundingError: credentials.WeaveCreditsRefusal(ctx)}
		}
	}
	if len(excluded) == 0 {
		for _, binding := range bindings {
			if binding == provider {
				return provider, nil
			}
		}
		return bindings[0], nil
	}
	permitted := make([]string, 0, len(bindings))
	for _, b := range bindings {
		if _, drop := excluded[b]; !drop {
			permitted = append(permitted, b)
		}
	}
	switch {
	case len(permitted) == 0 && len(bindings) == 1:
		return "", forcedModelRefused(conversation.RefusedByInstallation, model, fmt.Sprintf(
			"%s is only served by %s, which is excluded on this installation",
			model, bindings[0],
		))
	case len(permitted) == 0:
		return "", forcedModelRefused(conversation.RefusedByInstallation, model, fmt.Sprintf(
			"every provider serving %s (%s) is excluded on this installation",
			model, strings.Join(bindings, ", "),
		))
	}
	for _, b := range permitted {
		if b == provider {
			return provider, nil
		}
	}
	return permitted[0], nil
}

func (s *Service) forcePolicyExcludedModels(ctx context.Context) map[string]struct{} {
	return candidates.ExcludedModels(forcePolicyExclusionSources(ctx, s))
}

func forcePolicyExclusionSources(ctx context.Context, s *Service) candidates.ExclusionSources {
	if len(s.gatewayProvidersForRequest(ctx)) > 0 {
		return exclusionSources(ctx, s, nil)
	}
	return exclusionSources(ctx, s, installationAllowedModelSet(ctx))
}

func gatewayForcedBinding(
	model string, gateways map[string]struct{}, custom map[string][]string,
) (string, *ForcedModelExcludedError) {
	for _, provider := range custom[model] {
		if _, ok := gateways[provider]; ok {
			return provider, nil
		}
	}
	return "", forcedModelRefused(conversation.RefusedNoGatewayAlias, model, fmt.Sprintf(
		"%s isn't aliased by any of this installation's gateway keys", model))
}

func (s *Service) servableBindings(ctx context.Context, model, provider string) []string {
	m, ok := catalog.ByID(model)
	if !ok || len(m.Providers) == 0 {
		return []string{provider}
	}
	out := make([]string, 0, len(m.Providers))
	for _, b := range catalog.ForceServableBindingsPreferring(m, catalog.PreferredProviderFor(model, preferredProviderForRequest(ctx), planProvidersForRequest(ctx, s, nil))) {
		if s.credentials.KeyedProviders != nil {
			if _, keyed := s.credentials.KeyedProviders[b.Provider]; !keyed && credentials.UsableBYOK(ctx, b.Provider) == nil {
				continue
			}
		}
		out = append(out, b.Provider)
	}
	if len(out) == 0 {
		return []string{provider}
	}
	return out
}
