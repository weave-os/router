package proxy

import (
	"context"
	"errors"
	"testing"

	"github.com/stretchr/testify/require"

	"weave-os/router/internal/dispatch"
	"weave-os/router/internal/providers"
	"weave-os/router/internal/router"
	"weave-os/router/internal/translate"
)

func TestDispatchByProvider_CrossFormatEligibilityAndErrors(t *testing.T) {
	t.Run("primary build error propagates", func(t *testing.T) {
		var cf bool
		wantErr := errors.New("primary build failed")
		_, err := dispatchByProvider(
			router.Decision{Provider: providers.ProviderAnthropic},
			translate.EmitOptions{},
			&cf,
			nil,
			func(router.Decision, translate.EmitOptions) (dispatch.UpstreamAttempt, error) {
				return nil, wantErr
			},
		)
		require.ErrorIs(t, err, wantErr)
	})

	t.Run("lazy fallback build error restores crossFormat", func(t *testing.T) {
		var cf bool
		wantErr := errors.New("fallback build failed")
		attempt, err := dispatchByProvider(
			router.Decision{Provider: providers.ProviderAnthropic},
			translate.EmitOptions{},
			&cf,
			nil,
			func(d router.Decision, _ translate.EmitOptions) (dispatch.UpstreamAttempt, error) {
				if d.Provider == providers.ProviderConcentrate {
					return nil, wantErr
				}
				cf = true
				return func(context.Context, router.Decision, dispatch.Upstream) error { return nil }, nil
			},
		)
		require.NoError(t, err)
		require.True(t, cf)
		err = attempt(context.Background(), router.Decision{Provider: providers.ProviderConcentrate}, dispatch.Upstream{})
		require.ErrorIs(t, err, wantErr)
		require.True(t, cf, "failed fallback build must restore previous crossFormat")
	})

	t.Run("rejects fallback provider excluded by translation allowlist", func(t *testing.T) {
		var cf bool
		built := []string{}
		allowed := map[string]struct{}{providers.ProviderAnthropic: {}}
		attempt, err := dispatchByProvider(
			router.Decision{Provider: providers.ProviderAnthropic},
			translate.EmitOptions{},
			&cf,
			allowed,
			func(d router.Decision, _ translate.EmitOptions) (dispatch.UpstreamAttempt, error) {
				built = append(built, d.Provider)
				return func(context.Context, router.Decision, dispatch.Upstream) error { return nil }, nil
			},
		)
		require.NoError(t, err)
		err = attempt(context.Background(), router.Decision{Provider: providers.ProviderConcentrate}, dispatch.Upstream{})
		require.Error(t, err)
		require.Contains(t, err.Error(), "not translation-eligible")
		require.Equal(t, []string{providers.ProviderAnthropic}, built)
	})

	t.Run("keys by exact provider and restores crossFormat across switches", func(t *testing.T) {
		var cf bool
		built := []string{}
		allowed := map[string]struct{}{
			providers.ProviderConcentrateAnthropic: {},
			providers.ProviderAnthropic:            {},
			providers.ProviderConcentrate:          {},
		}
		attempt, err := dispatchByProvider(
			router.Decision{Provider: providers.ProviderConcentrateAnthropic},
			translate.EmitOptions{TargetProvider: providers.ProviderConcentrateAnthropic},
			&cf,
			allowed,
			func(d router.Decision, opts translate.EmitOptions) (dispatch.UpstreamAttempt, error) {
				require.Equal(t, d.Provider, opts.TargetProvider)
				built = append(built, d.Provider)
				if providers.FamilyFor(d.Provider) == providers.FamilyAnthropic {
					cf = true
				}
				return func(context.Context, router.Decision, dispatch.Upstream) error { return nil }, nil
			},
		)
		require.NoError(t, err)
		require.True(t, cf)

		// Switching to OpenAI-compat resets crossFormat=false.
		require.NoError(t, attempt(context.Background(), router.Decision{Provider: providers.ProviderConcentrate}, dispatch.Upstream{}))
		require.False(t, cf)
		require.Equal(t, []string{providers.ProviderConcentrateAnthropic, providers.ProviderConcentrate}, built)

		// Switching to a distinct Anthropic-family provider builds separately (not conflated with concentrate_anthropic).
		require.NoError(t, attempt(context.Background(), router.Decision{Provider: providers.ProviderAnthropic}, dispatch.Upstream{}))
		require.True(t, cf)
		require.Equal(t, []string{providers.ProviderConcentrateAnthropic, providers.ProviderConcentrate, providers.ProviderAnthropic}, built)

		// Switching back to cached OpenAI-compat restores crossFormat=false without rebuilding.
		require.NoError(t, attempt(context.Background(), router.Decision{Provider: providers.ProviderConcentrate}, dispatch.Upstream{}))
		require.False(t, cf)
		require.Len(t, built, 3)

		// Switching back to cached Anthropic restores crossFormat=true without rebuilding.
		require.NoError(t, attempt(context.Background(), router.Decision{Provider: providers.ProviderConcentrateAnthropic}, dispatch.Upstream{}))
		require.True(t, cf)
		require.Len(t, built, 3)
	})
}

func TestWrapAnthropicTierAttempt_RoutesCrossFamilyFallbacks(t *testing.T) {
	var cf bool
	nativeCalls := 0
	fallbackBuilt := []string{}
	fallbackErr := errors.New("tier fallback build failed")

	allowed := map[string]struct{}{
		providers.ProviderAnthropic:   {},
		providers.ProviderConcentrate: {},
		providers.ProviderOpenRouter:  {},
	}
	wrapped := wrapAnthropicTierAttempt(
		func(translate.EmitOptions, providers.PreparedRequest, translate.RouterNotice) dispatch.UpstreamAttempt {
			return func(context.Context, router.Decision, dispatch.Upstream) error {
				nativeCalls++
				return nil
			}
		},
		&cf,
		allowed,
		func(d router.Decision, opts translate.EmitOptions, _ string) (dispatch.UpstreamAttempt, error) {
			require.Equal(t, d.Provider, opts.TargetProvider)
			if d.Provider == providers.ProviderOpenRouter {
				return nil, fallbackErr
			}
			fallbackBuilt = append(fallbackBuilt, d.Provider)
			cf = true
			return func(context.Context, router.Decision, dispatch.Upstream) error { return nil }, nil
		},
	)
	attempt := wrapped(translate.EmitOptions{}, providers.PreparedRequest{}, translate.RouterNotice{Text: "marker"})

	// Native Anthropic stays on native tierAttempt with crossFormat=false.
	cf = true
	require.NoError(t, attempt(context.Background(), router.Decision{Provider: providers.ProviderAnthropic}, dispatch.Upstream{}))
	require.Equal(t, 1, nativeCalls)
	require.False(t, cf)

	// Disallowed provider is rejected.
	err := attempt(context.Background(), router.Decision{Provider: providers.ProviderOpenAI}, dispatch.Upstream{})
	require.Error(t, err)
	require.Contains(t, err.Error(), "not translation-eligible")

	// Allowed cross-family provider builds once and sets crossFormat=true.
	require.NoError(t, attempt(context.Background(), router.Decision{Provider: providers.ProviderConcentrate}, dispatch.Upstream{}))
	require.True(t, cf)
	require.Equal(t, []string{providers.ProviderConcentrate}, fallbackBuilt)

	// Failed lazy build restores crossFormat=true.
	err = attempt(context.Background(), router.Decision{Provider: providers.ProviderOpenRouter}, dispatch.Upstream{})
	require.ErrorIs(t, err, fallbackErr)
	require.True(t, cf)

	// Back to native sets crossFormat=false, then back to cached Concentrate restores crossFormat=true without rebuilding.
	require.NoError(t, attempt(context.Background(), router.Decision{Provider: providers.ProviderAnthropic}, dispatch.Upstream{}))
	require.False(t, cf)
	require.NoError(t, attempt(context.Background(), router.Decision{Provider: providers.ProviderConcentrate}, dispatch.Upstream{}))
	require.True(t, cf)
	require.Equal(t, []string{providers.ProviderConcentrate}, fallbackBuilt)
}

func TestDispatchByProvider_RejectsIneligiblePrimaryBeforeBuilding(t *testing.T) {
	for name, allowed := range map[string]map[string]struct{}{
		"excluded": {providers.ProviderAnthropic: {}},
		"empty":    {},
	} {
		t.Run(name, func(t *testing.T) {
			cf := true
			built := false
			target := router.Decision{Provider: providers.ProviderConcentrate}
			_, err := dispatchByProvider(target,
				translate.EmitOptions{}, &cf, allowed,
				func(router.Decision, translate.EmitOptions) (dispatch.UpstreamAttempt, error) {
					built = true
					return nil, nil
				})
			require.ErrorContains(t, err, "not translation-eligible")
			require.False(t, built)
			require.True(t, cf)
		})
	}
}

func TestDispatchByProvider_RescueStartsWithFreshFormat(t *testing.T) {
	for _, fail := range []bool{false, true} {
		cf := true // The previous attempt translated an Anthropic response.
		buildErr := errors.New("rescue preparation failed")
		attempt, err := dispatchByProvider(router.Decision{Provider: providers.ProviderConcentrate},
			translate.EmitOptions{}, &cf, nil,
			func(d router.Decision, opts translate.EmitOptions) (dispatch.UpstreamAttempt, error) {
				require.False(t, cf)
				require.Equal(t, d.Provider, opts.TargetProvider)
				if fail {
					return nil, buildErr
				}
				return func(context.Context, router.Decision, dispatch.Upstream) error { return nil }, nil
			})
		if fail {
			require.ErrorIs(t, err, buildErr)
			require.True(t, cf)
		} else {
			require.NoError(t, err)
			require.NotNil(t, attempt)
			require.False(t, cf)
		}
	}
}

func TestWrapAnthropicTierAttempt_EmptyAllowlist(t *testing.T) {
	cf := true
	wrapped := wrapAnthropicTierAttempt(
		func(translate.EmitOptions, providers.PreparedRequest, translate.RouterNotice) dispatch.UpstreamAttempt {
			return func(context.Context, router.Decision, dispatch.Upstream) error {
				t.Error("ineligible native provider reached dispatch")
				return nil
			}
		}, &cf, map[string]struct{}{},
		func(router.Decision, translate.EmitOptions, string) (dispatch.UpstreamAttempt, error) {
			t.Error("ineligible fallback reached builder")
			return nil, errors.New("unexpected build")
		})
	attempt := wrapped(translate.EmitOptions{}, providers.PreparedRequest{}, translate.RouterNotice{})
	for _, provider := range []string{providers.ProviderConcentrate, providers.ProviderAnthropic} {
		err := attempt(t.Context(), router.Decision{Provider: provider}, dispatch.Upstream{})
		require.ErrorContains(t, err, "not translation-eligible")
		require.True(t, cf)
	}
}
