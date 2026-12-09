package ingress

import (
	"errors"
	"log/slog"

	"weave-os/router/internal/refusal"
)

type DispatchErrorKind int

const (
	DispatchErrorNone DispatchErrorKind = iota
	DispatchErrorUpstreamStatus
	DispatchErrorNotImplemented
	DispatchErrorProviderNotConfigured
	DispatchErrorAnthropicFederationUnavailable
	DispatchErrorRequestNotJSONObject
	DispatchErrorResponsesChatCompletionsBody
	DispatchErrorNoEligibleProvider
	DispatchErrorAllowlistEmptiesPool
	DispatchErrorContextWindowExceeded
	DispatchErrorImageLimitExceeded
	DispatchErrorInvalidRoutingKnobs
	_
	DispatchErrorHMMUnavailable
	DispatchErrorPolicyUnavailable
	DispatchErrorClusterUnavailable
	DispatchErrorCreditsExhausted
	DispatchErrorSubscriptionPoolExhausted
	DispatchErrorSubscriptionPoolUnavailable
	DispatchErrorSubscriptionPoolThrottled
	DispatchErrorTranslationIntrinsicallyIncompatible
	DispatchErrorTranslationProviderUnavailable
	DispatchErrorUserSpendLimitReached
	DispatchErrorSpendLimitUnavailable
	DispatchErrorAnthropicCacheControlInvalid
	DispatchErrorForcedModelExcluded
	DispatchErrorForcedModelUnknown
	DispatchErrorPassthroughModelUnknown
	DispatchErrorForcedClusterUnsupportedStrategy
	DispatchErrorForcedClusterUnservable
	DispatchErrorRoutedModelIncompatible
	DispatchErrorGatewayServesNoModel
	DispatchErrorNoRoutableModels
	DispatchErrorPlanTargetMismatch
	DispatchErrorPlanOverrideRejected
	DispatchErrorPlanUnresolvable
	DispatchErrorPolicyPinUnavailable
	DispatchErrorHandoff
	DispatchErrorProductIneligible
	DispatchErrorClassifierHistory
	DispatchErrorClassifierInputTooLong
	DispatchErrorClassifierUnavailable
	DispatchErrorSpendCapReached
	DispatchErrorSubscriptionClientAppRefused
	DispatchErrorDecisionModelUnavailable
	DispatchErrorCompactionUnservable
	DispatchErrorClaudeEnterpriseOnly
	DispatchErrorWeaveCreditsDisabled
	DispatchErrorSubscriptionUnavailableForTurn
	DispatchErrorNoEligibleArm
	DispatchErrorInvalidRequest
)

type DispatchErrorClass struct {
	Kind          DispatchErrorKind
	Status        int
	Message       string
	RetryAfter    bool
	NoClientRetry bool
	LogLevel      string
	LogMessage    string
	Refusal       *refusal.Contract
}

func (k DispatchErrorKind) IsClientError() bool {
	switch k {
	case DispatchErrorClassifierHistory, DispatchErrorClassifierInputTooLong, DispatchErrorInvalidRequest:
		return true
	case DispatchErrorRequestNotJSONObject, DispatchErrorResponsesChatCompletionsBody, DispatchErrorNoEligibleProvider, DispatchErrorAllowlistEmptiesPool, DispatchErrorContextWindowExceeded, DispatchErrorImageLimitExceeded, DispatchErrorInvalidRoutingKnobs, DispatchErrorTranslationIntrinsicallyIncompatible, DispatchErrorAnthropicCacheControlInvalid, DispatchErrorForcedModelExcluded, DispatchErrorForcedModelUnknown, DispatchErrorPassthroughModelUnknown, DispatchErrorForcedClusterUnsupportedStrategy, DispatchErrorForcedClusterUnservable, DispatchErrorGatewayServesNoModel, DispatchErrorNoRoutableModels, DispatchErrorPlanOverrideRejected, DispatchErrorProductIneligible, DispatchErrorSubscriptionClientAppRefused, DispatchErrorNoEligibleArm:
		return true
	default:
		return false
	}
}

func LogDispatchErrorClass(log *slog.Logger, cls DispatchErrorClass, err error) {
	var invalid *InvalidRequestError
	if errors.As(err, &invalid) {
		log.Warn("Rejected invalid request", "field", invalid.Field, "reason", invalid.Reason)
		return
	}
	if err == nil {
		switch cls.LogLevel {
		case "warn":
			log.Warn("Dispatch rejected", "kind", cls.Kind, "status", cls.Status)
		case "error":
			log.Error("Dispatch failed", "kind", cls.Kind, "status", cls.Status)
		}
		return
	}
	switch cls.LogLevel {
	case "warn":
		log.Warn(cls.LogMessage, "err", err)
	case "error":
		log.Error(cls.LogMessage, "err", err)
	}
}

type ErrorVocabulary struct {
	Classify        func(error) (DispatchErrorClass, bool)
	TerminalMessage func(error) string
}

const OpenAIContextOverflowCode = "context_length_exceeded"

func OpenAIErrorCode(kind DispatchErrorKind) string {
	switch kind {
	case DispatchErrorContextWindowExceeded:
		return OpenAIContextOverflowCode
	case DispatchErrorInvalidRequest:
		return "invalid_request_error"
	default:
		return ""
	}
}
