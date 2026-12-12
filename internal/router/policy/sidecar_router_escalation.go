package policy

import (
	"context"
	"errors"

	"weave-os/router/internal/router/escalation"
)

func (r *SidecarRouter) ObservesEscalation(ctx context.Context) bool {
	observer, ok := r.decider.(escalation.Observer)
	return ok && escalation.Observes(ctx, observer)
}

func (r *SidecarRouter) ObserveEscalation(ctx context.Context, request escalation.ObserveRequest) (escalation.ObserveResponse, error) {
	observer, ok := r.decider.(escalation.Observer)
	if !ok {
		return escalation.ObserveResponse{}, errors.New("policy sidecar does not support escalation observations")
	}
	return observer.ObserveEscalation(ctx, request)
}
