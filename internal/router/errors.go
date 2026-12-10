package router

import (
	"errors"
	"fmt"
)

var ErrNoEligibleProvider = errors.New("router: no eligible provider for request")

var ErrAllowlistEmptiesPool = fmt.Errorf("router: model allowlist leaves no eligible candidates: %w", ErrNoEligibleProvider)

var ErrInvalidRoutingKnobs = errors.New("router: invalid routing knobs")

var ErrRoutingUnavailable = errors.New("router: routing unavailable")

var ErrHMMUnavailable = errors.New("hmm: policy router unavailable")

var ErrPolicyTransportUnavailable = errors.New("router: policy sidecar transport unavailable")

var ErrDecisionModelUnavailable = errors.New("decision model classifier unavailable")

func IsRoutingRejection(err error) bool {
	return errors.Is(err, ErrAllowlistEmptiesPool) ||
		errors.Is(err, ErrNoEligibleProvider) ||
		errors.Is(err, ErrInvalidRoutingKnobs) ||
		errors.Is(err, ErrPolicyPinUnavailable)
}
