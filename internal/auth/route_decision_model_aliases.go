package auth

import (
	"context"
	"fmt"
	"strings"

	"weave-os/router/internal/router"
)

type ModelNameResolver func(name string) (catalogID string, known bool)

func NormalizeRouteDecisionModelAliases(raw map[string]string, allowed map[string]struct{}, resolve ModelNameResolver) (map[string]string, error) {
	if len(raw) > maxModelAliases {
		return nil, fmt.Errorf("%w: %d entries exceeds the limit of %d", ErrInvalidModelAlias, len(raw), maxModelAliases)
	}
	trimmed := make(map[string]string, len(raw))
	modelsByAlias := make(map[string]string, len(raw))
	for model, alias := range raw {
		model = strings.TrimSpace(model)
		alias = strings.TrimSpace(alias)
		if model == "" || alias == "" {
			return nil, fmt.Errorf("%w: every entry needs a catalog model and a returned name", ErrInvalidModelAlias)
		}
		if strings.Contains(alias, ",") {
			return nil, fmt.Errorf("%w: %q contains a comma, which x-weave-allowed-models cannot carry", ErrInvalidModelAlias, alias)
		}
		if router.IsRoutingModel(model) {
			return nil, fmt.Errorf("%w: %q is a routing model, not a catalog model", ErrInvalidModelAlias, model)
		}
		if other, known := resolve(alias); known && other != model {
			return nil, fmt.Errorf("%w: %q names the catalog model %q, not %q", ErrInvalidModelAlias, alias, other, model)
		}
		if _, dup := trimmed[model]; dup {
			return nil, fmt.Errorf("%w: %q is listed more than once", ErrInvalidModelAlias, model)
		}
		if other, dup := modelsByAlias[alias]; dup {
			return nil, fmt.Errorf("%w: %q and %q both return %q", ErrInvalidModelAlias, other, model, alias)
		}
		modelsByAlias[alias] = model
		trimmed[model] = alias
	}
	return NormalizeModelAliases(trimmed, allowed)
}

func (s *Service) SetInstallationRouteDecisionModelAliases(ctx context.Context, externalID, installationID string, aliases map[string]string, allowed map[string]struct{}, resolve ModelNameResolver) (map[string]string, error) {
	normalized, err := NormalizeRouteDecisionModelAliases(aliases, allowed, resolve)
	if err != nil {
		return nil, err
	}
	if err := s.installations.UpdateRouteDecisionModelAliases(ctx, externalID, installationID, normalized); err != nil {
		return nil, err
	}
	s.invalidateInstallation(installationID)
	return normalized, nil
}
