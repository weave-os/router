package proxy

import (
	"context"
	"fmt"

	"weave-os/router/internal/dispatch"
	"weave-os/router/internal/providers"
	"weave-os/router/internal/router"
	"weave-os/router/internal/translate"
)

type providerAttemptEntry struct {
	attempt     dispatch.UpstreamAttempt
	crossFormat bool
}

type providerAttemptCache struct {
	entries        map[string]providerAttemptEntry
	activeProvider string
	crossFormat    *bool
	allowed        map[string]struct{}
	targetOpts     translate.EmitOptions
}

func (c *providerAttemptCache) accepts(provider string) bool {
	_, ok := c.allowed[provider]
	return c.allowed == nil || ok
}

func translationEligibilityError(provider string) error {
	return fmt.Errorf("provider %s is not translation-eligible for this request", provider)
}

func (c *providerAttemptCache) resolve(
	d router.Decision,
	build func(router.Decision, translate.EmitOptions) (dispatch.UpstreamAttempt, error),
) (dispatch.UpstreamAttempt, error) {
	entry, ok := c.entries[d.Provider]
	if !ok {
		if !c.accepts(d.Provider) {
			return nil, translationEligibilityError(d.Provider)
		}
		prevCF := *c.crossFormat
		*c.crossFormat = false
		attemptOpts := c.targetOpts
		attemptOpts.TargetProvider = d.Provider
		attempt, err := build(d, attemptOpts)
		if err != nil {
			*c.crossFormat = prevCF
			return nil, err
		}
		entry = providerAttemptEntry{attempt: attempt, crossFormat: *c.crossFormat}
		c.entries[d.Provider] = entry
		c.activeProvider = d.Provider
	} else if d.Provider != c.activeProvider {
		*c.crossFormat = entry.crossFormat
		c.activeProvider = d.Provider
	}
	return entry.attempt, nil
}

func dispatchByProvider(
	target router.Decision,
	targetOpts translate.EmitOptions,
	crossFormat *bool,
	allowedProviders map[string]struct{},
	build func(router.Decision, translate.EmitOptions) (dispatch.UpstreamAttempt, error),
) (dispatch.UpstreamAttempt, error) {
	cache := &providerAttemptCache{
		entries:     make(map[string]providerAttemptEntry),
		crossFormat: crossFormat,
		allowed:     allowedProviders,
		targetOpts:  targetOpts,
	}
	if !target.UserForcedModel() || cache.accepts(target.Provider) {
		if _, err := cache.resolve(target, build); err != nil {
			return nil, err
		}
	}
	return func(actx context.Context, d router.Decision, p dispatch.Upstream) error {
		attempt, err := cache.resolve(d, build)
		if err != nil {
			return err
		}
		return attempt(actx, d, p)
	}, nil
}

func wrapAnthropicTierAttempt(
	tierAttempt func(translate.EmitOptions, providers.PreparedRequest, translate.RouterNotice) dispatch.UpstreamAttempt,
	crossFormat *bool,
	allowedProviders map[string]struct{},
	buildFallback func(router.Decision, translate.EmitOptions, string) (dispatch.UpstreamAttempt, error),
) func(translate.EmitOptions, providers.PreparedRequest, translate.RouterNotice) dispatch.UpstreamAttempt {
	return func(targetOpts translate.EmitOptions, prep providers.PreparedRequest, targetNotice translate.RouterNotice) dispatch.UpstreamAttempt {
		native := tierAttempt(targetOpts, prep, targetNotice)
		cache := &providerAttemptCache{
			entries:        map[string]providerAttemptEntry{},
			activeProvider: providers.ProviderAnthropic,
			crossFormat:    crossFormat,
			allowed:        allowedProviders,
			targetOpts:     targetOpts,
		}
		return func(actx context.Context, d router.Decision, p dispatch.Upstream) error {
			if providers.FamilyFor(d.Provider) == providers.FamilyAnthropic {
				if !cache.accepts(d.Provider) {
					return translationEligibilityError(d.Provider)
				}
				*crossFormat = false
				cache.activeProvider = d.Provider
				return native(actx, d, p)
			}
			attempt, err := cache.resolve(d, func(dec router.Decision, opts translate.EmitOptions) (dispatch.UpstreamAttempt, error) {
				return buildFallback(dec, opts, targetNotice.Text)
			})
			if err != nil {
				return err
			}
			return attempt(actx, d, p)
		}
	}
}
