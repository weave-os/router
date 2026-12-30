package openai

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"time"

	"weave-os/router/internal/providers"
	"weave-os/router/internal/requestcontext"
)

const maxCodexModelCatalogBytes = 1 << 20

func (c *Client) FetchCodexModelCatalog(ctx context.Context, clientVersion string) (providers.CodexModelCatalog, error) {
	creds := codexSubscriptionCreds(ctx)
	if creds == nil {
		return providers.CodexModelCatalog{}, errors.New("codex model discovery requires ChatGPT OAuth and account ID")
	}
	endpoint, err := url.Parse(c.codexBaseURL + "/models")
	if err != nil {
		return providers.CodexModelCatalog{}, fmt.Errorf("parse Codex models endpoint: %w", err)
	}
	query := endpoint.Query()
	if clientVersion != "" {
		query.Set("client_version", clientVersion)
	}
	endpoint.RawQuery = query.Encode()
	requestCtx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	request, err := http.NewRequestWithContext(requestCtx, http.MethodGet, endpoint.String(), nil)
	if err != nil {
		return providers.CodexModelCatalog{}, fmt.Errorf("build Codex models request: %w", err)
	}
	request.Header.Set("Authorization", "Bearer "+string(creds.APIKey))
	request.Header.Set(codexAccountIDHeader, string(creds.AccountID))
	request.Header.Set(codexOriginatorHeader, codexOriginatorValue)
	request.Header.Set(codexUserAgentHeader, codexUserAgentValue)
	response, err := c.http.Do(request)
	if err != nil {
		return providers.CodexModelCatalog{}, fmt.Errorf("fetch Codex models: %w", err)
	}
	defer func() { _ = response.Body.Close() }()
	if response.StatusCode != http.StatusOK {
		return providers.CodexModelCatalog{}, fmt.Errorf("codex models endpoint returned HTTP %d", response.StatusCode)
	}
	catalog, err := io.ReadAll(io.LimitReader(response.Body, maxCodexModelCatalogBytes+1))
	if err != nil {
		return providers.CodexModelCatalog{}, fmt.Errorf("read Codex models: %w", err)
	}
	if len(catalog) > maxCodexModelCatalogBytes {
		return providers.CodexModelCatalog{}, fmt.Errorf("codex model catalog exceeds %d bytes", maxCodexModelCatalogBytes)
	}
	return providers.CodexModelCatalog{Body: catalog, ETag: response.Header.Get("ETag")}, nil
}

func copyServedHeaders(ctx context.Context, w http.ResponseWriter, upstream *http.Response, inbound http.Header) {
	requestcontext.ScopeCodexCatalogHint(ctx, upstream.Header, inbound)
	providers.CopyUpstreamHeaders(w, upstream)
}
