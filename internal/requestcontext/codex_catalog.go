package requestcontext

import (
	"bytes"
	"context"
	"net/http"

	"weave-os/router/internal/providers"
)

type codexCatalogRevisionContextKey struct{}

func WithCodexCatalogRevision(ctx context.Context, revision string) context.Context {
	return context.WithValue(ctx, codexCatalogRevisionContextKey{}, revision)
}

const codexCatalogRefreshETag = `W/"refresh"`

func ScopeCodexCatalogHint(ctx context.Context, upstream, inbound http.Header) {
	etag := upstream.Get(providers.CodexCatalogETagHeader)
	if etag == "" {
		return
	}
	upstream.Set(providers.CodexCatalogETagHeader, codexCatalogRefreshETag)
	revision, known := ctx.Value(codexCatalogRevisionContextKey{}).(string)
	if !known || !servedByCallerCodexLogin(ctx, inbound) {
		return
	}
	if revised := providers.ReviseCodexCatalogETag(etag, revision); revised != "" {
		upstream.Set(providers.CodexCatalogETagHeader, revised)
	}
}

func servedByCallerCodexLogin(ctx context.Context, inbound http.Header) bool {
	served, caller := CredentialsFromContext(ctx), ExtractClientCredentials(providers.ProviderOpenAI, inbound)
	return served != nil && caller != nil && served.OAuth && caller.OAuth &&
		bytes.Equal(served.AccountID, caller.AccountID) && bytes.Equal(served.APIKey, caller.APIKey)
}
