package proxy

import (
	"errors"
	"net/http"

	"weave-os/router/internal/ingress"
	"weave-os/router/internal/router"
	"weave-os/router/internal/translate"
)

func classifyPolicyDispatchError(err error) (ingress.DispatchErrorClass, bool) {
	switch {
	case errors.Is(err, router.ErrDecisionModelUnavailable):
		return ingress.DispatchErrorClass{
			Kind:       ingress.DispatchErrorDecisionModelUnavailable,
			Status:     http.StatusServiceUnavailable,
			Message:    "Router unavailable: decision model routing failed and no fallback is configured.",
			RetryAfter: true,
			LogLevel:   "error",
			LogMessage: "decision model routing unavailable",
		}, true
	case errors.Is(err, router.ErrHMMUnavailable):
		return ingress.DispatchErrorClass{
			Kind:       ingress.DispatchErrorHMMUnavailable,
			Status:     http.StatusServiceUnavailable,
			Message:    "Router unavailable: HMM policy router failed and no fallback is configured.",
			RetryAfter: true,
			LogLevel:   "error",
			LogMessage: "HMM routing unavailable",
		}, true
	case errors.Is(err, router.ErrStrategyUnavailable):
		return ingress.DispatchErrorClass{
			Kind:       ingress.DispatchErrorPolicyUnavailable,
			Status:     http.StatusServiceUnavailable,
			Message:    "Router unavailable: selected policy router is not configured.",
			RetryAfter: true,
			LogLevel:   "error",
			LogMessage: "Policy routing unavailable",
		}, true
	case errors.Is(err, router.ErrRoutingUnavailable):
		return ingress.DispatchErrorClass{
			Kind:       ingress.DispatchErrorClusterUnavailable,
			Status:     http.StatusServiceUnavailable,
			Message:    "Router unavailable: no routing policy could serve this request.",
			RetryAfter: true,
			LogLevel:   "error",
			LogMessage: "Routing unavailable",
		}, true
	case errors.Is(err, translate.ErrSchemaInlineBudgetExceeded):
		return ingress.DispatchErrorClass{
			Kind:       ingress.DispatchErrorToolSchemaTooLarge,
			Status:     http.StatusBadRequest,
			Message:    "Tool schema is too large after $ref expansion.",
			LogLevel:   "warn",
			LogMessage: "Rejected request: tool schema $ref expansion exceeded node budget",
		}, true
	default:
		return ingress.DispatchErrorClass{}, false
	}
}
