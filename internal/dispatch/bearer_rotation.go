package dispatch

import (
	"context"
	"errors"
	"strconv"
	"time"

	"weave-os/router/internal/providers"
	"weave-os/router/internal/requestcontext"
)

type bearerRotation struct {
	executor   *Executor
	externalID string
	index      int
}

func (r bearerRotation) pooled(ctx context.Context, provider string) bool {
	c := requestcontext.CredentialsFromContext(ctx)
	return c != nil && c.Source == requestcontext.SourceBYOK && c.BYOKProvider == provider && c.ExternalKeyID != "" && len(c.BackupKeys) > 0
}

func (r *bearerRotation) advance(ctx context.Context) bool {
	c := requestcontext.CredentialsFromContext(ctx)
	if r.index >= len(c.BackupKeys) {
		return false
	}
	r.externalID = c.ExternalKeyID
	r.index++
	return true
}

func (r bearerRotation) prepare(ctx context.Context, transport Transport, attempt Attempt) (context.Context, error) {
	if transport.Prepare != nil {
		prepared, err := transport.Prepare(ctx, attempt)
		if err != nil {
			return nil, err
		}
		ctx = prepared
	}
	provider := attempt.Target.Provider
	if r.index == 0 {
		return ctx, nil
	}
	c := requestcontext.CredentialsFromContext(ctx)
	if !r.pooled(ctx, provider) || c.ExternalKeyID != r.externalID || r.index > len(c.BackupKeys) {
		return ctx, errors.New("dispatch: BYOK binding changed during retry")
	}
	next := *c
	next.APIKey = c.BackupKeys[r.index-1]
	next.PrincipalID += ":backup:" + strconv.Itoa(r.index)
	return requestcontext.WithCredentials(ctx, &next), nil
}

func (r *bearerRotation) retryDelay(ctx context.Context, transport Transport, attempt Attempt, err error, deadline time.Time, hasAttempts, singleTarget bool) (time.Duration, bool) {
	if !providers.IsUpstreamRateLimited(err) || !r.pooled(ctx, attempt.Target.Provider) {
		return r.executor.sameBindingRetryDelay(transport, attempt, err, deadline, singleTarget && hasAttempts)
	}
	if !hasAttempts || attempt.SameBindingRetry >= MaxSameBindingRetries || !r.executor.now().Before(deadline) || !transport.canFailover(attempt, err) {
		return 0, false
	}
	return 0, r.advance(ctx)
}
