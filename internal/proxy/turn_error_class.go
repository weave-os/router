package proxy

import (
	"errors"
	"net/http"

	"weave-os/router/internal/credentials"
	"weave-os/router/internal/dispatch"
	"weave-os/router/internal/ingress"
	"weave-os/router/internal/telemetry/turnrecord"
	"weave-os/router/internal/translate"
)

func classifyTurnError(err error, stopReason string, invalidToolArgsBlocks int) turnrecord.TurnErrorClass {
	if err != nil {
		if errors.Is(err, translate.ErrResponsesContentFiltered) {
			return turnrecord.TurnErrorRefusal
		}
		if isUpstreamWatchdogError(err) {
			return turnrecord.TurnErrorStreamStalled
		}
		if dispatch.IsStreamTerminalMissing(err) {
			return turnrecord.TurnErrorStreamCut
		}
		if status := upstreamStatus(err); status != 0 {
			return classifyUpstreamStatus(status)
		}
		if class, ok := fundingRefusalTurnClass(err); ok {
			return class
		}
		switch dispatch.ClassifyStreamFailure(err, "") {
		case dispatch.StreamFailureIdleWatchdog, dispatch.StreamFailureOutputStallWatchdog, dispatch.StreamFailureSlowThroughputWatchdog:
			return turnrecord.TurnErrorStreamStalled
		case dispatch.StreamFailureClientCanceled:
			return turnrecord.TurnErrorClientCanceled
		case dispatch.StreamFailureDeadline, dispatch.StreamFailureUpstreamTimeout:
			return turnrecord.TurnErrorTimeout
		case dispatch.StreamFailureUpstreamEOF, dispatch.StreamFailureUpstreamReset, dispatch.StreamFailureUpstreamErrorFrame:
			return turnrecord.TurnErrorStreamCut
		default:
			return turnrecord.TurnErrorOther
		}
	}
	switch stopReason {
	case "refusal", "content_filter":
		return turnrecord.TurnErrorRefusal
	case "max_tokens", "length":
		return turnrecord.TurnErrorMaxTokens
	}
	if invalidToolArgsBlocks > 0 {
		return turnrecord.TurnErrorInvalidToolArgs
	}
	return ""
}

func classifyUpstreamStatus(status int) turnrecord.TurnErrorClass {
	switch {
	case status == http.StatusTooManyRequests:
		return turnrecord.TurnErrorRateLimited
	case status == http.StatusUnauthorized, status == http.StatusForbidden:
		return turnrecord.TurnErrorAuthRejected
	case status == http.StatusNotFound:
		return turnrecord.TurnErrorModelNotFound
	case status == http.StatusBadRequest, status == http.StatusRequestEntityTooLarge, status == http.StatusUnprocessableEntity:
		return turnrecord.TurnErrorInvalidRequest
	case status >= 500:
		return turnrecord.TurnErrorUpstream5xx
	case status >= 400:
		return turnrecord.TurnErrorUpstream4xx
	default:
		return turnrecord.TurnErrorOther
	}
}

func fundingRefusalTurnClass(err error) (turnrecord.TurnErrorClass, bool) {
	cls, ok := ClassifyDispatchError(err)
	if !ok {
		return "", false
	}
	switch cls.Kind {
	case ingress.DispatchErrorSubscriptionPoolThrottled:
		return turnrecord.TurnErrorRateLimited, true
	case ingress.DispatchErrorSubscriptionPoolExhausted:
		if errors.Is(err, credentials.ErrLinkedSeatsThrottled) {
			return turnrecord.TurnErrorRateLimited, true
		}
		return turnrecord.TurnErrorFundingRefused, true
	case ingress.DispatchErrorCreditsExhausted, ingress.DispatchErrorSpendCapReached, ingress.DispatchErrorUserSpendLimitReached,
		ingress.DispatchErrorWeaveCreditsDisabled, ingress.DispatchErrorSubscriptionUnavailableForTurn, ingress.DispatchErrorClaudeEnterpriseOnly:
		return turnrecord.TurnErrorFundingRefused, true
	default:
		return "", false
	}
}
