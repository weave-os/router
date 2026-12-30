package proxy

import (
	"context"
	_ "embed"
	"net/http"

	"weave-os/router/internal/observability"
	"weave-os/router/internal/providers"
)

//go:embed codex_bundled_models.json
var codexBundledCatalog []byte

func (s *Service) CodexSelectionCatalog(ctx context.Context, headers http.Header, clientVersion string) (providers.CodexModelCatalog, error) {
	catalog, err := s.CodexModelCatalog(ctx, headers, clientVersion)
	if err == nil {
		return catalog, nil
	}
	observability.FromContext(ctx).Debug("Serving bundled Codex model catalog", "err", err)
	body, err := codexCatalogForCaller(ctx, codexBundledCatalog)
	return providers.CodexModelCatalog{Body: body}, err
}
