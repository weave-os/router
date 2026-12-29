package proxy

import (
	"context"
	"errors"
	"net/http"
	"net/url"
	"strconv"
	"strings"

	"weave-os/router/internal/credentials"
	"weave-os/router/internal/dispatch"
	"weave-os/router/internal/inference"
	"weave-os/router/internal/jsonpath"
	"weave-os/router/internal/providers"
	"weave-os/router/internal/requestcontext"
	"weave-os/router/internal/telemetry/turnrecord"
	"weave-os/router/internal/translate"
)

const (
	upstreamCallFailedMessage        = "Upstream call failed."
	subscriptionPoolThrottledMessage = "All enrolled subscription accounts are rate-limited. Retry shortly."
	cortexDisplayName                = "Cortex"
)

var providerDisplayNames = map[string]string{
	providers.ProviderAnthropic:            "Anthropic",
	providers.ProviderAnthropicGateway:     "your gateway",
	providers.ProviderOpenAI:               "OpenAI",
	providers.ProviderOpenAIGateway:        "your gateway",
	providers.ProviderGoogle:               "Gemini",
	providers.ProviderOpenRouter:           "OpenRouter",
	providers.ProviderFireworks:            "Fireworks",
	providers.ProviderDeepInfra:            "DeepInfra",
	providers.ProviderBedrock:              "Bedrock",
	providers.ProviderMakora:               "Makora",
	providers.ProviderMiniMax:              "MiniMax",
	providers.ProviderTogether:             "Together",
	providers.ProviderXAI:                  "xAI",
	providers.ProviderMeta:                 "Meta",
	providers.ProviderWafer:                "Wafer",
	providers.ProviderWaferAnthropic:       "Wafer",
	providers.ProviderConcentrate:          "Concentrate",
	providers.ProviderConcentrateAnthropic: "Concentrate",
	providers.ProviderScenepond:            "Scenepond",
	providers.ProviderScenepondAnthropic:   "Scenepond",
}

func providerDisplayNameFor(provider, baseURL string) string {
	if baseURL == "" {
		return providerDisplayName(provider)
	}
	host, hostname := baseURL, ""
	if u, err := url.Parse(baseURL); err == nil && u.Host != "" {
		host, hostname = u.Host, u.Hostname()
	}
	if providers.IsCortexBaseURL(baseURL) || strings.HasSuffix(strings.ToLower(hostname), ".snowflakecomputing.com") {
		return cortexDisplayName
	}
	return "your gateway (" + host + ")"
}

func attemptProviderName(a dispatch.TracedAttempt) string {
	return providerDisplayNameFor(a.Target.Provider, a.BaseURL)
}

func providerDisplayName(provider string) string {
	if name, ok := providerDisplayNames[provider]; ok {
		return name
	}
	if provider == "" {
		return "The provider"
	}
	return provider
}

type failureWording struct {
	badge    string
	terminal string
}

func failureWordingFor(a dispatch.TracedAttempt) failureWording {
	status := upstreamStatus(a.Err)
	withStatus := func(text string) string {
		if status == 0 {
			return text
		}
		return text + " (" + strconv.Itoa(status) + ")"
	}
	if providers.IsUpstreamCyberPolicyRefusal(a.Err) {
		return failureWording{"declined the request", "declined the request"}
	}
	if limit, ok := codexUsageLimitOf(a); ok {
		return limit.wording()
	}
	if quotaUnverified(a.Err) {
		return failureWording{"could not verify its subscription quota", "subscription quota unverified"}
	}
	if wording, exhausted := subscriptionPoolExhaustedWording(a.Err, status, withStatus); exhausted {
		return wording
	}
	if errors.Is(a.Err, credentials.ErrSubscriptionPoolThrottled) {
		return failureWording{"had every subscription seat rate-limited", "subscription seats rate-limited"}
	}
	if errors.Is(a.Err, credentials.ErrSubscriptionPoolUnavailable) {
		return failureWording{"had no usable subscription seat", "no usable subscription seat"}
	}
	if errors.Is(a.Err, translate.ErrToolCallTruncated) {
		return failureWording{"ran out of output tokens mid tool call", "tool call cut off by the output token limit"}
	}
	if errors.Is(a.Err, translate.ErrCustomToolArguments) {
		return failureWording{"sent malformed tool arguments", "malformed tool call arguments"}
	}
	switch turnrecord.TurnErrorClass(a.Diagnosis.ErrorClass) {
	case turnrecord.TurnErrorStreamStalled:
		return failureWording{"stalled", "stream stalled"}
	case turnrecord.TurnErrorTimeout:
		return failureWording{"timed out", "timeout"}
	case turnrecord.TurnErrorRateLimited:
		if status == providerOverloadedStatus {
			return failureWording{"was overloaded", withStatus("overloaded")}
		}
		return failureWording{"was rate-limited", withStatus("rate limited")}
	case turnrecord.TurnErrorUpstream5xx:
		return failureWording{"returned a " + strconv.Itoa(status), "server error " + strconv.Itoa(status)}
	case turnrecord.TurnErrorStreamCut:
		return failureWording{"cut the stream", "stream cut"}
	case turnrecord.TurnErrorRefusal:
		return failureWording{"declined the request", "declined the request"}
	case turnrecord.TurnErrorClientCanceled:
		return failureWording{"was canceled", "request canceled"}
	default:
	}
	if isUpstreamContextOverflow(a.Err) {
		return failureWording{"found the conversation too long for its context window", withStatus("context window exceeded")}
	}
	if providers.IsUpstreamCredentialRefusal(a.Err) {
		return failureWording{"refused our account credential", withStatus("refused our account credential")}
	}
	if status >= 400 && status < 500 {
		if a.Diagnosis.BodyTranslated && attemptOwner(a) == turnrecord.FailureOwnerRouter {
			return failureWording{"rejected our translated request", withStatus("rejected our translated request")}
		}
		return failureWording{"rejected the request", withStatus("rejected the request")}
	}
	return failureWording{"failed", "error"}
}

func subscriptionPoolExhaustedWording(err error, status int, withStatus func(string) string) (failureWording, bool) {
	if !errors.Is(err, credentials.ErrSubscriptionPoolExhausted) {
		return failureWording{}, false
	}
	switch {
	case status == http.StatusUnauthorized || status == http.StatusForbidden:
		return failureWording{"rejected the subscription login", "subscription login rejected"}, true
	case credentials.CodexModelQuotaExhausted(err):
		return failureWording{"had no included quota left for that model", "included quota for that model exhausted"}, true
	case upstreamServerFailure(err):
		return failureWording{"was overloaded", withStatus("subscription seats overloaded")}, true
	default:
		return failureWording{"had no subscription capacity", "subscription capacity exhausted"}, true
	}
}

func rescueDetailLine(a dispatch.TracedAttempt) string {
	owner := attemptOwner(a)
	if owner == "" || owner == turnrecord.FailureOwnerUnknown {
		return ""
	}
	if _, limited := codexUsageLimitOf(a); limited || isUpstreamContextOverflow(a.Err) {
		return translate.RescueDetailPrefix + attemptProviderName(a) + " " + failureWordingFor(a).badge + "\n\n"
	}
	return translate.RescueDetailPrefix + attemptProviderName(a) + " " + failureWordingFor(a).badge + " (" + string(owner) + " issue)\n\n"
}

func withRescueDetail(marker, detail string) string {
	if marker == "" || detail == "" {
		return marker
	}
	return marker + detail
}

func lastFailureDetail(trace *dispatch.AttemptTrace) string {
	last, ok := trace.LastFailure()
	if !ok {
		return ""
	}
	return rescueDetailLine(last)
}

type attributedError struct {
	err     error
	message string
	prefix  string
}

func (e attributedError) Error() string { return e.err.Error() }
func (e attributedError) Unwrap() error { return e.err }

func attributeTerminalError(trace *dispatch.AttemptTrace, err error) error {
	if err == nil || trace == nil || trace.HideDetails() {
		return err
	}
	last, ok := trace.LastFailure()
	if !ok || !errors.Is(err, last.Err) {
		return err
	}
	return attributeAttempt(last, trace.RetriesOf(last), err)
}

func attributeCodexUsageLimitAbort(trace *dispatch.AttemptTrace, err error) error {
	if err == nil || trace == nil || trace.HideDetails() {
		return err
	}
	last, ok := trace.LastFailure()
	if !ok {
		return err
	}
	last.Err = err
	if _, limited := codexUsageLimitOf(last); !limited {
		return err
	}
	return attributeAttempt(last, trace.RetriesOf(last), err)
}

func attributeStreamError(ctx context.Context, provider string, err error) error {
	trace := attemptTraceFromContext(ctx)
	if err == nil || trace.HideDetails() {
		return err
	}
	var attributed attributedError
	if errors.As(err, &attributed) {
		return err
	}
	a := dispatch.TracedAttempt{
		Target:    inference.Target{Provider: provider},
		BaseURL:   requestcontext.EffectiveBaseURL(ctx, trace.ServingBaseURL()),
		Err:       err,
		Diagnosis: inference.AttemptDiagnosis{ErrorClass: string(classifyTurnError(err, "", 0))},
	}
	a.Diagnosis.FailureOwner = string(classifyFailureOwner(failureOwnerInput{Err: err}))
	return attributeAttempt(a, 0, err)
}

func attributeAttempt(a dispatch.TracedAttempt, retries int, err error) error {
	prefix := attributionPrefix(a, retries)
	message := attributedTerminalMessage(a, prefix)
	if message == "" && prefix == "" {
		return err
	}
	return attributedError{err: err, message: message, prefix: prefix}
}

func attributionPrefix(a dispatch.TracedAttempt, retries int) string {
	limit, limited := codexUsageLimitOf(a)
	if attemptOwner(a) == turnrecord.FailureOwnerRouter && !limited {
		return ""
	}
	var outcome string
	switch status := upstreamStatus(a.Err); {
	case limited:
		outcome = limit.badge()
	case status == http.StatusTooManyRequests:
		outcome = "returned 429 (rate limited)"
	case status == providerOverloadedStatus:
		outcome = "returned 529 (overloaded)"
	case status >= 500:
		outcome = "returned " + strconv.Itoa(status) + " (server error)"
	case status >= 400:
		outcome = "returned " + strconv.Itoa(status) + " (" + failureWordingFor(a).badge + ")"
	default:
		switch turnrecord.TurnErrorClass(a.Diagnosis.ErrorClass) {
		case turnrecord.TurnErrorTimeout:
			outcome = "timed out"
		case turnrecord.TurnErrorStreamStalled:
			outcome = "stalled mid-stream"
		case turnrecord.TurnErrorStreamCut:
			outcome = "cut the stream"
		default:
			return ""
		}
	}
	prefix := attemptProviderName(a) + " " + outcome
	switch {
	case retries == 1:
		prefix += " after 1 router retry"
	case retries > 1:
		prefix += " after " + strconv.Itoa(retries) + " router retries"
	}
	return prefix
}

func terminalMessageFor(a dispatch.TracedAttempt) string {
	return attributedTerminalMessage(a, attributionPrefix(a, 0))
}

func attributedTerminalMessage(a dispatch.TracedAttempt, prefix string) string {
	if limit, ok := codexUsageLimitOf(a); ok && prefix != "" {
		if msg := upstreamErrorText(limit.upstream); msg != "" {
			return prefix + ": " + msg
		}
		return prefix + "."
	}
	wording := failureWordingFor(a).terminal
	provider := attemptProviderName(a)
	switch attemptOwner(a) {
	case turnrecord.FailureOwnerProvider:
		if prefix != "" {
			if msg := upstreamErrorText(a.Err); msg != "" {
				return prefix + ": " + msg
			}
			return prefix + " (provider issue)."
		}
		return "Provider " + provider + " failed: " + wording + "."
	case turnrecord.FailureOwnerRouter:
		return "Router error: " + strings.TrimPrefix(provider+" "+wording, "The provider ") + "."
	case turnrecord.FailureOwnerClient:
		return "Request rejected by " + provider + ": " + wording + "."
	default:
		return ""
	}
}

const maxUpstreamErrorText = 500

func upstreamErrorText(err error) string {
	var body []byte
	var resp *providers.UpstreamErrorResponse
	var statusErr *providers.UpstreamStatusError
	switch {
	case errors.As(err, &resp):
		body = resp.Body
	case errors.As(err, &statusErr):
		body = statusErr.Body
	}
	if !jsonpath.ValidBytes(body) {
		return ""
	}
	for _, path := range []string{"error.message", "message"} {
		if msg := jsonpath.GetBytes(body, path); msg.Type == jsonpath.String {
			text := strings.TrimSpace(msg.String())
			if len(text) > maxUpstreamErrorText {
				text = strings.ToValidUTF8(text[:maxUpstreamErrorText], "") + "…"
			}
			return text
		}
	}
	return ""
}

func TerminalErrorMessage(err error) string {
	var attributed attributedError
	if errors.As(err, &attributed) && attributed.message != "" {
		return attributed.message
	}
	if errors.Is(err, credentials.ErrSubscriptionPoolThrottled) {
		return subscriptionPoolThrottledMessage
	}
	return upstreamCallFailedMessage
}

func attributedErrorBody(body []byte, err error) []byte {
	var attributed attributedError
	if !errors.As(err, &attributed) || attributed.prefix == "" || !jsonpath.ValidBytes(body) {
		return body
	}
	for _, path := range []string{"error.message", "message"} {
		msg := jsonpath.GetBytes(body, path)
		if msg.Type != jsonpath.String {
			continue
		}
		if strings.HasPrefix(msg.String(), attributed.prefix) {
			return body
		}
		text := attributed.prefix
		if msg.String() != "" {
			text += ": " + msg.String()
		}
		out, _ := jsonpath.SetBytes(body, path, text)
		return out
	}
	return body
}

func attributedStreamFailure(err error) string {
	var attributed attributedError
	if errors.As(err, &attributed) && attributed.prefix != "" {
		return attributed.prefix + "."
	}
	return "upstream stream failed"
}
