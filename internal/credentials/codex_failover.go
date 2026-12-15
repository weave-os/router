package credentials

import (
	"context"
	"encoding/json"
	"errors"
	"math"
	"net/http"
	"time"

	"weave-os/router/internal/credentials/usage"
	"weave-os/router/internal/providers"
	"weave-os/router/internal/router"
)

var CodexQuotaErrorTypes = map[string]struct{}{
	"usage_limit_reached": {},
	"insufficient_quota":  {},
}

const CodexQuotaWindowMinutes = 5 * 60

func CodexExhaustionWindow(resetAt time.Time, now time.Time) usage.Window {
	minutes := CodexQuotaWindowMinutes
	if !resetAt.IsZero() {
		if untilReset := int(resetAt.Sub(now).Minutes()) + 1; untilReset > minutes {
			minutes = untilReset
		}
	}
	return usage.Window{UsedPercent: 1, WindowMinutes: minutes, ResetAt: resetAt}
}

func CodexSubscriptionModelRejected(err error) bool {
	var buffered *providers.UpstreamErrorResponse
	if !errors.As(err, &buffered) || (buffered.Status != http.StatusBadRequest && buffered.Status != http.StatusNotFound) {
		return false
	}
	var errorEnvelope struct {
		Error struct {
			Code  string `json:"code"`
			Type  string `json:"type"`
			Param string `json:"param"`
		} `json:"error"`
	}
	if jsonErr := json.Unmarshal(buffered.Body, &errorEnvelope); jsonErr != nil {
		return false
	}
	switch errorEnvelope.Error.Code {
	case "model_not_found", "unsupported_model", "model_not_available":
		return true
	}
	return errorEnvelope.Error.Param == "model" && errorEnvelope.Error.Type == "invalid_request_error"
}

func CodexSubscriptionModelUnavailable(model string) error {
	body, _ := json.Marshal(map[string]any{
		"error": map[string]string{
			"type":    "invalid_request_error",
			"code":    "model_not_found",
			"param":   "model",
			"message": "The model " + router.StripDateSuffix(model) + " is unavailable to this subscription.",
		},
	})
	return &providers.UpstreamErrorResponse{Status: http.StatusNotFound, Body: body}
}

func CodexOAuthCredentialRejected(err error) bool {
	var buffered *providers.UpstreamErrorResponse
	if !errors.As(err, &buffered) {
		return false
	}
	if buffered.Status == http.StatusUnauthorized {
		return true
	}
	if buffered.Status != http.StatusForbidden {
		return false
	}
	var env struct {
		Error struct {
			Type string `json:"type"`
		} `json:"error"`
	}
	if jsonErr := json.Unmarshal(buffered.Body, &env); jsonErr != nil || env.Error.Type == "" {
		return true
	}
	if _, quota := CodexQuotaErrorTypes[env.Error.Type]; quota {
		return true
	}
	return env.Error.Type == "authentication_error" || env.Error.Type == "permission_error"
}

type codexQuotaError struct {
	Type            string `json:"type"`
	ResetsAt        int64  `json:"resets_at"`
	ResetsInSeconds int64  `json:"resets_in_seconds"`
}

func parseCodexQuotaError(err error) (codexQuotaError, bool) {
	var buffered *providers.UpstreamErrorResponse
	if !errors.As(err, &buffered) {
		return codexQuotaError{}, false
	}
	var env struct {
		Error codexQuotaError `json:"error"`
	}
	var malformedField *json.UnmarshalTypeError
	if jsonErr := json.Unmarshal(buffered.Body, &env); jsonErr != nil && !errors.As(jsonErr, &malformedField) {
		return codexQuotaError{}, false
	}
	_, knownQuotaType := CodexQuotaErrorTypes[env.Error.Type]
	return env.Error, knownQuotaType
}

const codexModelQuotaErrorType = "model_usage_limit_reached"

func CodexModelQuotaExhausted(err error) bool {
	quota, _ := parseCodexQuotaError(err)
	return quota.Type == codexModelQuotaErrorType
}

func CodexQuotaExhaustion(err error) (time.Time, bool) {
	quota, spent := parseCodexQuotaError(err)
	if !spent || quota.ResetsAt <= 0 {
		return time.Time{}, spent
	}
	return time.Unix(quota.ResetsAt, 0).UTC(), true
}

func CodexQuotaResetAsOf(err error, now time.Time) (time.Time, bool) {
	quota, spent := parseCodexQuotaError(err)
	switch {
	case !spent:
		return time.Time{}, false
	case quota.ResetsAt > 0:
		return time.Unix(quota.ResetsAt, 0).UTC(), true
	case quota.ResetsInSeconds > 0 && quota.ResetsInSeconds <= int64(math.MaxInt64/time.Second):
		return now.Add(time.Duration(quota.ResetsInSeconds) * time.Second), true
	default:
		return time.Time{}, true
	}
}

func CodexSubscriptionRotates(credentialCtx context.Context, err error) bool {
	if !ServedOnCodexSubscription(credentialCtx) {
		return false
	}
	_, quotaSpent := CodexQuotaExhaustion(err)
	return quotaSpent || CodexOAuthCredentialRejected(err) || CodexSubscriptionModelRejected(err) || providers.IsRetryable(err)
}
