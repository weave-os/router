package credentials

import (
	"context"
	"errors"
	"strconv"

	"weave-os/router/internal/requestcontext"
)

type BearerCursor struct {
	externalID       string
	primaryPrincipal string
	index            int
}

func HasBearerPool(ctx context.Context, provider string) bool {
	c := requestcontext.CredentialsFromContext(ctx)
	return c != nil && c.Source == requestcontext.SourceBYOK && c.BYOKProvider == provider && c.ExternalKeyID != "" && len(c.BackupKeys) > 0
}

func (r *BearerCursor) Advance(ctx context.Context) bool {
	c := requestcontext.CredentialsFromContext(ctx)
	if r.index >= len(c.BackupKeys) {
		return false
	}
	if r.index == 0 {
		r.externalID = c.ExternalKeyID
		r.primaryPrincipal = c.PrincipalID
	}
	r.index++
	return true
}

func (r BearerCursor) Apply(ctx context.Context, provider string) (context.Context, error) {
	if r.index == 0 {
		return ctx, nil
	}
	c := requestcontext.CredentialsFromContext(ctx)
	if !HasBearerPool(ctx, provider) || c.ExternalKeyID != r.externalID || r.index > len(c.BackupKeys) {
		return ctx, errors.New("credentials: BYOK binding changed during retry")
	}
	next := *c
	next.APIKey = c.BackupKeys[r.index-1]
	next.PrincipalID = r.primaryPrincipal + ":backup:" + strconv.Itoa(r.index)
	return requestcontext.WithCredentials(ctx, &next), nil
}
