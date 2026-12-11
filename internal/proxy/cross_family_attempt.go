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

func (c *providerAttemptCache) resolve(
	d router.Decision,
	build func(router.Decision, translate.EmitOptions) (dispatch.UpstreamAttempt, error),
) (dispatch.UpstreamAttempt, error) {
	entry, ok := c.entries[d.Provider]
	if !ok {
		if len(c.allowed) > 0 {
			if _, allowed := c.allowed[d.Provider]; !allowed {
				return nil, fmt.Errorf("fallback provider %s is not translation-eligible for this request", d.Provider)
			}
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
	primaryAttempt, err := build(target, targetOpts)
	if err != nil {
		return nil, err
	}
	cache := &providerAttemptCache{
		entries: map[string]providerAttemptEntry{
			target.Provider: {attempt: primaryAttempt, crossFormat: *crossFormat},
		},
		activeProvider: target.Provider,
		crossFormat:    crossFormat,
		allowed:        allowedProviders,
		targetOpts:     targetOpts,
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
