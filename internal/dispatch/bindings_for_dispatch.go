package dispatch

import (
	"log/slog"
	"maps"
	"slices"

	"weave-os/router/internal/router"
	"weave-os/router/internal/router/catalog"
)

type BindingRequest struct {
	Decision                 router.Decision
	DeploymentKeyedProviders map[string]struct{}
	CustomerKeyedProviders   map[string]struct{}
	SubscriptionServes       bool
	Excluded                 map[string]struct{}
	ImageCount               int
	UserForced               bool
	ForceModel               bool
	Health                   *BindingHealth
	Log                      *slog.Logger
}

func OrderedBindings(req BindingRequest) []catalog.ProviderBinding {
	decision := req.Decision
	if req.DeploymentKeyedProviders == nil {
		if binding, ok := catalog.BindingFor(decision.Model, decision.Provider); ok &&
			!binding.AcceptsImageCount(req.ImageCount) && !req.UserForced {
			return nil
		}
		return []catalog.ProviderBinding{{Provider: decision.Provider}}
	}
	return req.Health.usable(req.Log, decision.Model, orderedKeyedBindings(req), callerFundedProviders(req))
}

func callerFundedProviders(req BindingRequest) map[string]struct{} {
	if !req.SubscriptionServes {
		return req.CustomerKeyedProviders
	}
	funded := maps.Clone(req.CustomerKeyedProviders)
	if funded == nil {
		funded = map[string]struct{}{}
	}
	funded[req.Decision.Provider] = struct{}{}
	return funded
}

func orderedKeyedBindings(req BindingRequest) []catalog.ProviderBinding {
	decision := req.Decision
	primary := catalog.ProviderBinding{Provider: decision.Provider}
	_, primaryExcluded := req.Excluded[decision.Provider]
	indexedBindings, imagePrimaryExcluded, ok := imageCapableBindings(catalog.EnumerateBindings(decision.Model, eligibleProviders(req)), req)
	if !ok {
		return nil
	}
	primaryExcluded = primaryExcluded || imagePrimaryExcluded
	bindings := make([]catalog.ProviderBinding, 0, len(indexedBindings))
	for _, binding := range indexedBindings {
		bindings = append(bindings, binding.ProviderBinding)
	}
	if len(bindings) == 0 {
		if primaryExcluded {
			return nil
		}
		if req.ForceModel {
			if _, known := catalog.ByID(decision.Model); known {
				return nil
			}
		}
		return []catalog.ProviderBinding{primary}
	}
	if decision.Metadata != nil && decision.Metadata.SelectedArmID != "" {
		bindings, found := prioritizeSelectedArmBinding(
			indexedBindings,
			decision.Model,
			decision.Provider,
			decision.Metadata.SelectedUpstreamID,
			decision.Metadata.BindingIndex,
		)
		if found {
			return customerKeyedFirst(bindings, req.CustomerKeyedProviders)
		}
	}
	return customerKeyedFirst(withPrimaryFirst(bindings, primary, primaryExcluded), req.CustomerKeyedProviders)
}

func customerKeyedFirst(bindings []catalog.ProviderBinding, customerKeyed map[string]struct{}) []catalog.ProviderBinding {
	if len(customerKeyed) == 0 || len(bindings) < 3 {
		return bindings
	}
	alternatives := slices.Clone(bindings[1:])
	slices.SortStableFunc(alternatives, func(a, b catalog.ProviderBinding) int {
		_, aKeyed := customerKeyed[a.Provider]
		_, bKeyed := customerKeyed[b.Provider]
		switch {
		case aKeyed == bKeyed:
			return 0
		case aKeyed:
			return -1
		default:
			return 1
		}
	})
	return append([]catalog.ProviderBinding{bindings[0]}, alternatives...)
}

func eligibleProviders(req BindingRequest) map[string]struct{} {
	available := req.DeploymentKeyedProviders
	if req.SubscriptionServes || len(req.CustomerKeyedProviders) > 0 {
		available = maps.Clone(available)
		maps.Copy(available, req.CustomerKeyedProviders)
	}
	if req.SubscriptionServes {
		available[req.Decision.Provider] = struct{}{}
	}
	if len(req.Excluded) == 0 {
		return available
	}
	filtered := make(map[string]struct{}, len(available))
	for p := range available {
		if _, drop := req.Excluded[p]; !drop {
			filtered[p] = struct{}{}
		}
	}
	return filtered
}

func imageCapableBindings(indexedBindings []catalog.IndexedBinding, req BindingRequest) (_ []catalog.IndexedBinding, primaryExcluded, ok bool) {
	if req.ImageCount <= 0 {
		return indexedBindings, false, true
	}
	filtered := make([]catalog.IndexedBinding, 0, len(indexedBindings))
	imageFiltered := false
	for _, binding := range indexedBindings {
		if binding.AcceptsImageCount(req.ImageCount) {
			filtered = append(filtered, binding)
			continue
		}
		imageFiltered = true
		if binding.Provider == req.Decision.Provider {
			primaryExcluded = true
		}
	}
	if !imageFiltered || len(filtered) > 0 {
		return filtered, primaryExcluded, true
	}
	if req.UserForced {
		return indexedBindings, false, true
	}
	return nil, false, false
}

func withPrimaryFirst(bindings []catalog.ProviderBinding, primary catalog.ProviderBinding, primaryExcluded bool) []catalog.ProviderBinding {
	if len(bindings) == 1 && !primaryExcluded {
		return []catalog.ProviderBinding{primary}
	}
	if bindings[0].Provider == primary.Provider {
		return bindings
	}
	if primaryExcluded {
		return bindings
	}
	out := []catalog.ProviderBinding{primary}
	for _, b := range bindings {
		if b.Provider != primary.Provider {
			out = append(out, b)
		}
	}
	return out
}

func prioritizeSelectedArmBinding(
	bindings []catalog.IndexedBinding,
	catalogID string,
	provider string,
	upstreamID string,
	bindingIndex int,
) ([]catalog.ProviderBinding, bool) {
	ordered := make([]catalog.ProviderBinding, 0, len(bindings))
	for _, binding := range bindings {
		if binding.Index != bindingIndex || binding.Provider != provider {
			continue
		}
		if catalog.UpstreamIDFor(catalogID, binding.UpstreamID) != upstreamID {
			return nil, false
		}
		ordered = append(ordered, binding.ProviderBinding)
		break
	}
	if len(ordered) == 0 {
		return nil, false
	}
	for _, binding := range bindings {
		if binding.Index != bindingIndex {
			ordered = append(ordered, binding.ProviderBinding)
		}
	}
	return ordered, true
}
