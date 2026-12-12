package dispatch

import (
	"context"
	"errors"
	"fmt"

	"weave-os/router/internal/auth"
	"weave-os/router/internal/inference"
	"weave-os/router/internal/providers"
	"weave-os/router/internal/router"
	"weave-os/router/internal/router/catalog"
	"weave-os/router/internal/translate"
)

var ErrDelegatedModelNotAllowed = errors.New("model not allowed by delegated session token")

func (u Upstream) prepareDelegatedModelAttempt(ctx context.Context, decision router.Decision, prep providers.PreparedRequest) (providers.PreparedRequest, error) {
	if auth.DelegatedModelScopeFrom(ctx) == nil {
		return prep, nil
	}
	if !auth.DelegatedModelAllowed(ctx, decision.Model) {
		return providers.PreparedRequest{}, ErrDelegatedModelNotAllowed
	}
	prep, err := translate.PrepareWithoutProviderModelFallback(prep, decision.Provider)
	if err != nil {
		return providers.PreparedRequest{}, fmt.Errorf("%w: %w", ErrTargetMismatch, err)
	}
	if _, planned := u.client.(targetGuard); planned {
		return prep, nil
	}
	target := inference.Target{CatalogID: decision.Model, Provider: decision.Provider}
	if binding, ok := catalog.BindingFor(decision.Model, decision.Provider); ok {
		target.UpstreamID = binding.UpstreamID
	}
	return prep, ValidatePreparedTarget(prep, target)
}

func checkDelegatedModelPassthrough(ctx context.Context) error {
	if auth.DelegatedModelScopeFrom(ctx) != nil {
		return ErrDelegatedModelNotAllowed
	}
	return nil
}
