package dispatch

import (
	"context"
	"net/http"

	"weave-os/router/internal/providers"
	"weave-os/router/internal/router"
)

type Upstream struct {
	client providers.Client
}

func NewUpstream(client providers.Client) Upstream {
	return Upstream{client: client}
}

func (u Upstream) Proxy(ctx context.Context, decision router.Decision, prep providers.PreparedRequest, w http.ResponseWriter, r *http.Request) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	prep, err := u.prepareDelegatedModelAttempt(ctx, decision, prep)
	if err != nil {
		return err
	}
	return u.client.Proxy(ctx, decision, prep, w, r)
}

func (u Upstream) Passthrough(ctx context.Context, prep providers.PreparedRequest, w http.ResponseWriter, r *http.Request) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	if err := checkDelegatedModelPassthrough(ctx); err != nil {
		return err
	}
	return u.client.Passthrough(ctx, prep, w, r)
}
