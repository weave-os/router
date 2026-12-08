package credentials

import (
	"context"
	"net/http"

	"weave-os/router/internal/requestcontext"
)

func CustomerCredential(ctx context.Context, headers http.Header, provider string) *requestcontext.Credentials {
	creds := Resolve(RequestFactsFrom(ctx, headers), provider, Suppression{}).Credentials
	if creds == nil || creds.CredentialError != nil || len(creds.APIKey) == 0 {
		return nil
	}
	return creds
}
