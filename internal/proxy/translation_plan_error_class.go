package proxy

import (
	"errors"
	"net/http"

	"weave-os/router/internal/ingress"
)

func translationPlanErrorClass(err error) ingress.DispatchErrorClass {
	switch {
	case errors.Is(err, ErrTranslationIntrinsicallyIncompatible):
		return ingress.DispatchErrorClass{
			Kind:       ingress.DispatchErrorTranslationIntrinsicallyIncompatible,
			Status:     http.StatusBadRequest,
			Message:    "This request requires a native compatibility path that the router does not support.",
			LogLevel:   "warn",
			LogMessage: "Translation requirements are intrinsically incompatible",
		}
	case errors.Is(err, ErrTranslationCompatibleProviderUnavailable):
		return ingress.DispatchErrorClass{
			Kind:       ingress.DispatchErrorTranslationProviderUnavailable,
			Status:     http.StatusServiceUnavailable,
			Message:    "No compatible provider is currently available for this request.",
			RetryAfter: true,
			LogLevel:   "warn",
			LogMessage: "Compatible translation provider unavailable",
		}
	case errors.Is(err, ErrTranslationExcludedByPlan):
		return ingress.DispatchErrorClass{
			Kind:          ingress.DispatchErrorTranslationExcludedByPlan,
			Status:        http.StatusBadRequest,
			Message:       "No model included in your plan can serve this request with its current tools, settings, or conversation history. Remove any provider-specific tools or settings, or start a new session if the restriction comes from earlier turns.",
			NoClientRetry: true,
			LogLevel:      "warn",
			LogMessage:    "Translation requirements exclude every model the plan permits",
		}
	default:
		return ingress.DispatchErrorClass{}
	}
}
