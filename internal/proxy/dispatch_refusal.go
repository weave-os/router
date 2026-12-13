package proxy

import (
	"errors"

	"weave-os/router/internal/dispatch"
	"weave-os/router/internal/ingress"
	"weave-os/router/internal/refusal"
	"weave-os/router/internal/router/eligibility"
)

func isModelAccessRefusal(err error) bool {
	return errors.Is(err, eligibility.ErrModelIneligible) || errors.Is(err, dispatch.ErrDelegatedModelNotAllowed)
}

func modelAccessRefusalClass(err error) ingress.DispatchErrorClass {
	if errors.Is(err, eligibility.ErrModelIneligible) {
		return refusalClass(ingress.DispatchErrorProductIneligible, refusal.ProductIneligible,
			"This model is not included in your plan. Pick a model your plan covers.",
			"warn", "Rejected request: model is not eligible for the caller's product")
	}
	return refusalClass(ingress.DispatchErrorDelegatedModelRejected, refusal.DelegatedModelRejected,
		refusal.DelegatedModelRejected.Contract().Message, "warn", "Delegated session model rejected")
}

func refusalClass(kind ingress.DispatchErrorKind, reason refusal.Kind, message, logLevel, logMessage string) ingress.DispatchErrorClass {
	contract := reason.Contract()
	return ingress.DispatchErrorClass{
		Kind:          kind,
		Status:        contract.Status,
		Message:       message,
		RetryAfter:    contract.RetryAfter,
		NoClientRetry: contract.NoClientRetry,
		LogLevel:      logLevel,
		LogMessage:    logMessage,
		Refusal:       &contract,
	}
}
