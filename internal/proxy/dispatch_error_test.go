package proxy_test

import (
	"errors"
	"fmt"
	"net/http"
	"strings"
	"testing"

	"weave-os/router/internal/billing"
	"weave-os/router/internal/credentials"
	"weave-os/router/internal/dispatch"
	"weave-os/router/internal/ingress"
	"weave-os/router/internal/providers"
	"weave-os/router/internal/proxy"
	"weave-os/router/internal/router"
	"weave-os/router/internal/router/decisionmodel"
	"weave-os/router/internal/router/hmm"
	"weave-os/router/internal/router/hmm/selection"
	"weave-os/router/internal/router/policy"
	"weave-os/router/internal/translate"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestClassifyDispatchError_UnknownErrorIsUnmatched(t *testing.T) {
	_, ok := proxy.ClassifyDispatchError(errors.New("boom"))
	assert.False(t, ok, "an error not matching any known sentinel must not be classified")
}

func TestClassifyDispatchError_InvalidClientRequest(t *testing.T) {
	invalid := &ingress.InvalidRequestError{Field: "max_tokens", Reason: "must be a positive integer"}
	cls, ok := proxy.ClassifyDispatchError(fmt.Errorf("request validation: %w", invalid))
	require.True(t, ok)
	assert.Equal(t, ingress.DispatchErrorInvalidRequest, cls.Kind)
	assert.Equal(t, http.StatusBadRequest, cls.Status)
	assert.Equal(t, "max_tokens: must be a positive integer", cls.Message)
	assert.True(t, cls.Kind.IsClientError())
	assert.Equal(t, "invalid_request_error", ingress.OpenAIErrorCode(cls.Kind))
}

func TestClassifyDispatchError_ClaudeEnterpriseOnlyIsNotRetryable(t *testing.T) {
	classification, ok := proxy.ClassifyDispatchError(fmt.Errorf("dispatch: %w", credentials.ErrClaudeEnterpriseSubscriptionUnavailable))
	require.True(t, ok)
	require.Equal(t, http.StatusPaymentRequired, classification.Status)
	require.True(t, classification.NoClientRetry)
	require.False(t, classification.RetryAfter)
	require.Equal(t, "warn", classification.LogLevel)
	require.Contains(t, classification.Message, "Enterprise-only billing")
}

func TestClassifyDispatchError_ImageLimitExceeded(t *testing.T) {
	err := fmt.Errorf("route: %w", policy.ErrImageLimitExceeded)
	classification, ok := proxy.ClassifyDispatchError(err)
	require.True(t, ok)
	assert.Equal(t, ingress.DispatchErrorImageLimitExceeded, classification.Kind)
	assert.Equal(t, http.StatusBadRequest, classification.Status)
	assert.True(t, classification.Kind.IsClientError())
	assert.Equal(t, "Request image count exceeds every eligible model's limit", classification.LogMessage)
}

func TestClassifyDispatchError_SubscriptionPoolFailures(t *testing.T) {
	tests := []struct {
		name       string
		err        error
		kind       ingress.DispatchErrorKind
		statusCode int
		logLevel   string
	}{
		{name: "exhausted", err: credentials.ErrSubscriptionPoolExhausted, kind: ingress.DispatchErrorSubscriptionPoolExhausted, statusCode: http.StatusTooManyRequests, logLevel: "warn"},
		{name: "unavailable", err: credentials.ErrSubscriptionPoolUnavailable, kind: ingress.DispatchErrorSubscriptionPoolUnavailable, statusCode: http.StatusServiceUnavailable, logLevel: "error"},
		{name: "throttled", err: credentials.ErrSubscriptionPoolThrottled, kind: ingress.DispatchErrorSubscriptionPoolThrottled, statusCode: http.StatusTooManyRequests, logLevel: "warn"},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			classification, ok := proxy.ClassifyDispatchError(fmt.Errorf("dispatch: %w", test.err))
			require.True(t, ok)
			require.Equal(t, test.kind, classification.Kind)
			require.Equal(t, test.statusCode, classification.Status)
			require.Equal(t, test.logLevel, classification.LogLevel)
			require.True(t, classification.RetryAfter)
		})
	}
}

func TestClassifyDispatchError_ProviderNotConfigured(t *testing.T) {
	// This is the exact wrapping service.go's dispatch switch uses (fmt.Errorf("%w: %s", ErrProviderNotConfigured, name)).
	err := fmt.Errorf("%w: %s", proxy.ErrProviderNotConfigured, "some-provider")

	cls, ok := proxy.ClassifyDispatchError(err)

	require.True(t, ok, "ErrProviderNotConfigured must be classified")
	assert.Equal(t, ingress.DispatchErrorProviderNotConfigured, cls.Kind)
	assert.Equal(t, http.StatusBadGateway, cls.Status)
	assert.Equal(t, "Provider not configured.", cls.Message)
	assert.False(t, cls.RetryAfter)
	assert.False(t, cls.Kind.IsClientError(), "provider-not-configured is an upstream/routing problem, not a client-input one")
}

func TestClassifyDispatchError_ExecutorSentinels(t *testing.T) {
	cls, ok := proxy.ClassifyDispatchError(fmt.Errorf("%w: %s", dispatch.ErrProviderNotConfigured, "some-provider"))
	require.True(t, ok)
	assert.Equal(t, ingress.DispatchErrorProviderNotConfigured, cls.Kind)
	assert.Equal(t, http.StatusBadGateway, cls.Status)

	cls, ok = proxy.ClassifyDispatchError(fmt.Errorf("attempt: %w", dispatch.ErrTargetMismatch))
	require.True(t, ok)
	assert.Equal(t, ingress.DispatchErrorPlanTargetMismatch, cls.Kind)
	assert.Equal(t, http.StatusBadGateway, cls.Status)
	assert.Equal(t, "error", cls.LogLevel)
	assert.False(t, cls.Kind.IsClientError())
}

func TestClassifyDispatchError_PlanResolution(t *testing.T) {
	requestOverride := &policy.ResolutionError{Code: policy.ResolutionErrorInvalidOverride, Purpose: policy.PurposeAnthropicMessages, Source: policy.OverrideSourceRequest}
	cls, ok := proxy.ClassifyDispatchError(fmt.Errorf("resolve: %w", requestOverride))
	require.True(t, ok)
	assert.Equal(t, ingress.DispatchErrorPlanOverrideRejected, cls.Kind)
	assert.Equal(t, http.StatusBadRequest, cls.Status)
	assert.True(t, cls.Kind.IsClientError())

	deploymentOverride := &policy.ResolutionError{Code: policy.ResolutionErrorInvalidOverride, Purpose: policy.PurposeAnthropicMessages, Source: policy.OverrideSourceDeployment}
	cls, ok = proxy.ClassifyDispatchError(deploymentOverride)
	require.True(t, ok)
	assert.Equal(t, ingress.DispatchErrorPlanUnresolvable, cls.Kind)
	assert.Equal(t, http.StatusServiceUnavailable, cls.Status)
	assert.True(t, cls.RetryAfter)
	assert.False(t, cls.Kind.IsClientError())

	noBinding := &policy.ResolutionError{Code: policy.ResolutionErrorNoEligibleBinding, Purpose: policy.PurposeAnthropicMessages}
	cls, ok = proxy.ClassifyDispatchError(noBinding)
	require.True(t, ok)
	assert.Equal(t, ingress.DispatchErrorPlanUnresolvable, cls.Kind)
	assert.Equal(t, http.StatusServiceUnavailable, cls.Status)
}

func TestClassifyDispatchError_UpstreamStatusErrorPreservesStatus(t *testing.T) {
	err := &providers.UpstreamStatusError{Status: http.StatusTooManyRequests}

	cls, ok := proxy.ClassifyDispatchError(err)

	require.True(t, ok)
	assert.Equal(t, ingress.DispatchErrorUpstreamStatus, cls.Kind)
	assert.Equal(t, http.StatusTooManyRequests, cls.Status)
}

func TestClassifyDispatchError_UpstreamErrorResponsePreservesStatus(t *testing.T) {
	err := &providers.UpstreamErrorResponse{Status: http.StatusTooManyRequests, Body: []byte(`{"error":{"message":"rate limited"}}`)}

	cls, ok := proxy.ClassifyDispatchError(err)

	require.True(t, ok)
	assert.Equal(t, ingress.DispatchErrorUpstreamStatus, cls.Kind)
	assert.Equal(t, http.StatusTooManyRequests, cls.Status)
}

func TestClassifyDispatchError_RoutingUnavailableRetriesAndLogsError(t *testing.T) {
	cls, ok := proxy.ClassifyDispatchError(router.ErrRoutingUnavailable)

	require.True(t, ok)
	assert.NotContains(t, cls.Message, "cluster")
	assert.Equal(t, http.StatusServiceUnavailable, cls.Status)
	assert.True(t, cls.RetryAfter)
	assert.Equal(t, "error", cls.LogLevel)
}

// Wrapped routing sentinels must classify identically to the bare ones.
func TestClassifyDispatchError_RoutingSentinelsKeepStatusAndKind(t *testing.T) {
	cases := []struct {
		name       string
		err        error
		kind       ingress.DispatchErrorKind
		status     int
		retryAfter bool
	}{
		{"no eligible provider", router.ErrNoEligibleProvider, ingress.DispatchErrorNoEligibleProvider, http.StatusBadRequest, false},
		{"allowlist empties pool", router.ErrAllowlistEmptiesPool, ingress.DispatchErrorAllowlistEmptiesPool, http.StatusBadRequest, false},
		{"invalid routing knobs", router.ErrInvalidRoutingKnobs, ingress.DispatchErrorInvalidRoutingKnobs, http.StatusBadRequest, false},
		{"routing unavailable", router.ErrRoutingUnavailable, ingress.DispatchErrorClusterUnavailable, http.StatusServiceUnavailable, true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			for _, err := range []error{tc.err, fmt.Errorf("hard-pin: %w", tc.err)} {
				cls, ok := proxy.ClassifyDispatchError(err)
				require.True(t, ok, "expected %v to be classified", err)
				assert.Equal(t, tc.kind, cls.Kind)
				assert.Equal(t, tc.status, cls.Status)
				assert.Equal(t, tc.retryAfter, cls.RetryAfter)
				assert.NotContains(t, strings.ToLower(cls.Message), "cluster")
				assert.NotContains(t, strings.ToLower(cls.LogMessage), "cluster")
			}
		})
	}
}

func TestClassifyDispatchError_NoEligibleProviderIsClientErrorAndWarns(t *testing.T) {
	cls, ok := proxy.ClassifyDispatchError(router.ErrNoEligibleProvider)

	require.True(t, ok)
	assert.Equal(t, http.StatusBadRequest, cls.Status)
	assert.True(t, cls.Kind.IsClientError())
	assert.Equal(t, "warn", cls.LogLevel)
	assert.False(t, cls.RetryAfter)
}

// ErrAllowlistEmptiesPool wraps ErrNoEligibleProvider, so switch ordering is
// load-bearing: the generic case must not match first and misattribute the cause.
func TestClassifyDispatchError_AllowlistEmptiesPoolPrecedesNoEligibleProvider(t *testing.T) {
	cls, ok := proxy.ClassifyDispatchError(router.ErrAllowlistEmptiesPool)

	require.True(t, ok)
	assert.Equal(t, ingress.DispatchErrorAllowlistEmptiesPool, cls.Kind)
	assert.NotEqual(t, ingress.DispatchErrorNoEligibleProvider, cls.Kind, "must not fall through to the generic no-eligible-provider case")
	assert.Equal(t, http.StatusBadRequest, cls.Status)
	assert.True(t, cls.Kind.IsClientError())
	assert.Equal(t, "warn", cls.LogLevel)
	assert.False(t, cls.RetryAfter)
	assert.Contains(t, cls.Message, "allowlist")
}

func TestClassifyDispatchError_RLAndHMMUnavailableRetry(t *testing.T) {
	for _, err := range []error{hmm.ErrHMMUnavailable, decisionmodel.ErrUnavailable} {
		cls, ok := proxy.ClassifyDispatchError(err)
		require.True(t, ok, "expected %v to be classified", err)
		assert.Equal(t, http.StatusServiceUnavailable, cls.Status)
		assert.True(t, cls.RetryAfter)
	}
}

func TestClassifyDispatchError_SpendCapIs402WithoutTopUpCTA(t *testing.T) {
	cls, ok := proxy.ClassifyDispatchError(credentials.ErrSpendCapSubscriptionUnavailable)

	require.True(t, ok, "the spend-cap sentinel must be classified")
	assert.Equal(t, ingress.DispatchErrorSpendCapReached, cls.Kind)
	assert.Equal(t, http.StatusPaymentRequired, cls.Status)
	assert.Contains(t, cls.Message, "spend cap")
	assert.NotContains(t, cls.Message, "credits", "a reached cap must not claim the balance is depleted")
}

func TestClassifyDispatchError_CreditsExhaustedIs402(t *testing.T) {
	cls, ok := proxy.ClassifyDispatchError(credentials.ErrCreditsExhaustedSubscriptionUnavailable)

	require.True(t, ok, "the credits-exhausted sentinel must be classified")
	assert.Equal(t, ingress.DispatchErrorCreditsExhausted, cls.Kind)
	assert.Equal(t, http.StatusPaymentRequired, cls.Status)
	assert.Contains(t, cls.Message, "credits are exhausted", "the client message must explain the depleted balance")
	assert.Contains(t, cls.Message, "weave-router", "the client message must surface the top-up CTA")
	assert.Equal(t, "warn", cls.LogLevel)
	assert.False(t, cls.RetryAfter, "a retry won't help until credits are added")
}

func TestClassifyDispatchError_NotImplementedDoesNotLog(t *testing.T) {
	cls, ok := proxy.ClassifyDispatchError(providers.ErrNotImplemented)

	require.True(t, ok)
	assert.Equal(t, http.StatusNotImplemented, cls.Status)
	assert.Empty(t, cls.LogLevel)
}

func TestClassifyDispatchError_TranslationIntrinsicIncompatibilityIs400(t *testing.T) {
	cls, ok := proxy.ClassifyDispatchError(proxy.ErrTranslationIntrinsicallyIncompatible)

	require.True(t, ok)
	assert.Equal(t, ingress.DispatchErrorTranslationIntrinsicallyIncompatible, cls.Kind)
	assert.Equal(t, http.StatusBadRequest, cls.Status)
	assert.True(t, cls.Kind.IsClientError())
	assert.False(t, cls.RetryAfter)
}

func TestClassifyDispatchError_TranslationCompatibleProviderUnavailableIs503(t *testing.T) {
	cls, ok := proxy.ClassifyDispatchError(proxy.ErrTranslationCompatibleProviderUnavailable)

	require.True(t, ok)
	assert.Equal(t, ingress.DispatchErrorTranslationProviderUnavailable, cls.Kind)
	assert.Equal(t, http.StatusServiceUnavailable, cls.Status)
	assert.False(t, cls.Kind.IsClientError())
	assert.True(t, cls.RetryAfter)
}

func TestClassifyDispatchError_UserSpendLimitReachedIs402(t *testing.T) {
	err := fmt.Errorf("%w: spent 5 of 5 usd micros", billing.ErrUserMonthlySpendLimitReached)

	cls, ok := proxy.ClassifyDispatchError(err)

	require.True(t, ok)
	assert.Equal(t, ingress.DispatchErrorUserSpendLimitReached, cls.Kind)
	assert.Equal(t, http.StatusPaymentRequired, cls.Status)
	assert.False(t, cls.RetryAfter)
	assert.Equal(t, "warn", cls.LogLevel)
	assert.False(t, cls.Kind.IsClientError())
}

func TestClassifyDispatchError_SpendLimitUnavailableFailsClosed503(t *testing.T) {
	err := fmt.Errorf("%w: %v", billing.ErrSpendLimitCheckUnavailable, errors.New("pg down"))

	cls, ok := proxy.ClassifyDispatchError(err)

	require.True(t, ok)
	assert.Equal(t, ingress.DispatchErrorSpendLimitUnavailable, cls.Kind)
	assert.Equal(t, http.StatusServiceUnavailable, cls.Status)
	assert.True(t, cls.RetryAfter)
	assert.Equal(t, "error", cls.LogLevel)
}

func TestClassifyDispatchError_AnthropicCacheControlOverflowIs400(t *testing.T) {
	// Mirror the wrapping service.go uses: fmt.Errorf("emit body: %w", emitErr).
	err := fmt.Errorf("emit body: %w", fmt.Errorf("%w: got 5, maximum is 4", translate.ErrAnthropicCacheControlOverflow))

	cls, ok := proxy.ClassifyDispatchError(err)

	require.True(t, ok, "ErrAnthropicCacheControlOverflow must be classified, not fall through to a generic 502")
	assert.Equal(t, ingress.DispatchErrorAnthropicCacheControlInvalid, cls.Kind)
	assert.Equal(t, http.StatusBadRequest, cls.Status)
	assert.True(t, cls.Kind.IsClientError(), "the client's own explicit breakpoints exceeded capacity, not an upstream/routing problem")
	assert.Equal(t, "warn", cls.LogLevel)
	assert.False(t, cls.RetryAfter)
	assert.NotContains(t, cls.Message, "emit body:", "the internal wrap-chain prefix must not leak into the client-facing message")
	assert.Contains(t, cls.Message, "got 5, maximum is 4", "the validator's dynamic detail must survive unwrapping")
	assert.Equal(t, "Anthropic cache_control breakpoint capacity exceeded: got 5, maximum is 4", cls.Message)
}

func TestClassifyDispatchError_AnthropicCacheControlInvalidTTLOrderingIs400(t *testing.T) {
	err := fmt.Errorf("emit body: %w", fmt.Errorf("%w: ttl=1h cache_control must not follow ttl=5m", translate.ErrAnthropicCacheControlInvalid))

	cls, ok := proxy.ClassifyDispatchError(err)

	require.True(t, ok)
	assert.Equal(t, ingress.DispatchErrorAnthropicCacheControlInvalid, cls.Kind)
	assert.Equal(t, http.StatusBadRequest, cls.Status)
	assert.True(t, cls.Kind.IsClientError())
	assert.NotContains(t, cls.Message, "emit body:", "the internal wrap-chain prefix must not leak into the client-facing message")
	assert.Contains(t, cls.Message, "ttl=1h cache_control must not follow ttl=5m")
}

func TestClassifyDispatchError_ForcedModelUnknownIs400(t *testing.T) {
	cls, ok := proxy.ClassifyDispatchError(&proxy.ForcedModelUnknownError{Model: "gpt-"})

	require.True(t, ok)
	assert.Equal(t, ingress.DispatchErrorForcedModelUnknown, cls.Kind)
	assert.Equal(t, http.StatusBadRequest, cls.Status)
	assert.True(t, cls.Kind.IsClientError(), "an unresolvable force is a client-input problem")
	assert.Contains(t, cls.Message, "gpt-", "the caller must see the value that failed to resolve")
	assert.Equal(t, "warn", cls.LogLevel)
}

func TestClassifyDispatchError_PassthroughModelUnknownIs400(t *testing.T) {
	err := fmt.Errorf("turn loop: %w", &proxy.PassthroughModelUnknownError{Model: "auto"})

	cls, ok := proxy.ClassifyDispatchError(err)

	require.True(t, ok)
	assert.Equal(t, ingress.DispatchErrorPassthroughModelUnknown, cls.Kind)
	assert.Equal(t, http.StatusBadRequest, cls.Status)
	assert.True(t, cls.Kind.IsClientError())
	assert.Contains(t, cls.Message, `"auto"`, "the caller must see the value that failed to resolve")
	assert.NotContains(t, cls.Message, "provider keys", "an unknown passthrough model is not a credentials problem")
	assert.NotContains(t, cls.Message, "admin", "blind-experiment passthrough must not blame an org setting it isn't caused by")
}

func TestClassifyDispatchError_PassthroughModelUnknownFromRoutingPolicyPointsAtAdmin(t *testing.T) {
	cls, ok := proxy.ClassifyDispatchError(&proxy.PassthroughModelUnknownError{Model: "auto", RoutingPolicyPassthrough: true})

	require.True(t, ok)
	assert.Equal(t, ingress.DispatchErrorPassthroughModelUnknown, cls.Kind)
	assert.Contains(t, cls.Message, "ask your org admin to enable automatic routing")
}

func TestClassifyDispatchError_ForcedClusterUnsupportedStrategyIs400(t *testing.T) {
	cls, ok := proxy.ClassifyDispatchError(&proxy.ForcedClusterUnsupportedStrategyError{
		Cluster:  "maximum",
		Strategy: "cluster",
	})

	require.True(t, ok)
	assert.Equal(t, ingress.DispatchErrorForcedClusterUnsupportedStrategy, cls.Kind)
	assert.Equal(t, http.StatusBadRequest, cls.Status)
	assert.True(t, cls.Kind.IsClientError())
	assert.Contains(t, cls.Message, "maximum")
	assert.Contains(t, cls.Message, proxy.ForceClusterHeader, "the caller must be told which header to clear")
}

// The unservable error is raised inside the policy router, so it must classify
// through the wrap chain Route returns it in — not just bare.
func TestClassifyDispatchError_ForcedClusterUnservableIs400(t *testing.T) {
	err := fmt.Errorf("route: %w", &policy.ForcedClusterUnservableError{
		Cluster: "explore",
		Reason:  `"explore" is not a routing cluster on this installation`,
	})

	cls, ok := proxy.ClassifyDispatchError(err)

	require.True(t, ok)
	assert.Equal(t, ingress.DispatchErrorForcedClusterUnservable, cls.Kind)
	assert.Equal(t, http.StatusBadRequest, cls.Status)
	assert.True(t, cls.Kind.IsClientError(), "a bad cluster label is a client error, not a sidecar outage")
	assert.Contains(t, cls.Message, "explore")
	assert.NotContains(t, cls.Message, "route:", "the internal wrap prefix must not leak to the client")
}

// Build-time intrinsic-incompatibility must classify as a clear 502.
func TestClassifyDispatchError_RoutedModelIncompatibleIs502(t *testing.T) {
	err := fmt.Errorf("translate anthropic request to gemini: %w", translate.ErrGeminiUnsignedToolHistory)

	cls, ok := proxy.ClassifyDispatchError(err)

	require.True(t, ok)
	assert.Equal(t, ingress.DispatchErrorRoutedModelIncompatible, cls.Kind)
	assert.Equal(t, http.StatusBadGateway, cls.Status)
	assert.False(t, cls.Kind.IsClientError(), "the routed model was incompatible, not the client's request")
	assert.Equal(t, "warn", cls.LogLevel)
}

func TestClassifyDispatchError_ReasoningIncompatibleClassifiesAsRoutedModelIncompatible(t *testing.T) {
	err := fmt.Errorf("emit body: %w", translate.ErrReasoningIncompatible)

	cls, ok := proxy.ClassifyDispatchError(err)

	require.True(t, ok)
	assert.Equal(t, ingress.DispatchErrorRoutedModelIncompatible, cls.Kind)
	assert.Equal(t, http.StatusBadGateway, cls.Status)
}

// TestClassifyDispatchError_GatewayServesNoModel: sidecar wraps both sentinels;
// the specific one must win over the generic "router unavailable" shape.
func TestClassifyDispatchError_GatewayServesNoModel(t *testing.T) {
	err := fmt.Errorf("hmm_embedding: no eligible candidate: %w: %w",
		policy.ErrGatewayServesNoDeployedModel, hmm.ErrHMMUnavailable)

	cls, ok := proxy.ClassifyDispatchError(err)

	require.True(t, ok)
	assert.Equal(t, ingress.DispatchErrorGatewayServesNoModel, cls.Kind)
	assert.Equal(t, http.StatusBadRequest, cls.Status)
	assert.Contains(t, cls.Message, "model aliases")
	assert.False(t, cls.RetryAfter, "retrying cannot fix a configuration that routes nowhere")
	assert.True(t, cls.Kind.IsClientError())
}

func TestClassifyDispatchError_NoRoutableModels(t *testing.T) {
	err := fmt.Errorf("hmm_embedding: no eligible candidate: %w: %w",
		policy.ErrNoRoutableModels, hmm.ErrHMMUnavailable)

	cls, ok := proxy.ClassifyDispatchError(err)

	require.True(t, ok)
	assert.Equal(t, ingress.DispatchErrorNoRoutableModels, cls.Kind)
	assert.Equal(t, http.StatusBadRequest, cls.Status)
	assert.False(t, cls.RetryAfter)
}

func TestClassifyDispatchError_NoEligibleArmIsNotAnOutage(t *testing.T) {
	err := fmt.Errorf("hmm_embedding: arm selection: %w: %w",
		policy.ErrNoEligibleArm, hmm.ErrHMMUnavailable)

	cls, ok := proxy.ClassifyDispatchError(err)

	require.True(t, ok)
	assert.Equal(t, http.StatusBadRequest, cls.Status)
	assert.False(t, cls.RetryAfter, "every retry of the same turn meets the same eligibility")
	assert.True(t, cls.NoClientRetry)
	assert.NotContains(t, cls.Message, "Router unavailable")
	assert.Contains(t, cls.Message, "No model can serve this request")
}

func TestClassifyDispatchError_InvalidClassifierOutputStaysAnOutage(t *testing.T) {
	err := fmt.Errorf("hmm_embedding: arm selection: %w: %w",
		selection.ErrInvalidClassifierOutput, hmm.ErrHMMUnavailable)

	cls, ok := proxy.ClassifyDispatchError(err)

	require.True(t, ok)
	assert.Equal(t, ingress.DispatchErrorHMMUnavailable, cls.Kind)
	assert.Equal(t, http.StatusServiceUnavailable, cls.Status)
	assert.True(t, cls.RetryAfter)
}

func TestClassifyDispatchError_NoProviderCredentials(t *testing.T) {
	err := fmt.Errorf("hmm_embedding: no eligible candidate: %w: %w",
		policy.ErrNoProviderCredentials, hmm.ErrHMMUnavailable)

	cls, ok := proxy.ClassifyDispatchError(err)

	require.True(t, ok)
	assert.Equal(t, ingress.DispatchErrorNoEligibleProvider, cls.Kind)
	assert.Equal(t, http.StatusBadRequest, cls.Status)
	assert.Contains(t, cls.Message, "add a provider key")
	assert.Contains(t, cls.Message, "re-enable an excluded provider")
	assert.False(t, cls.RetryAfter)
}

func TestClassifyDispatchError_HMMUnavailableStaysAnOutage(t *testing.T) {
	cls, ok := proxy.ClassifyDispatchError(fmt.Errorf("hmm: sidecar decide: %w", hmm.ErrHMMUnavailable))

	require.True(t, ok)
	assert.Equal(t, ingress.DispatchErrorHMMUnavailable, cls.Kind)
	assert.Equal(t, http.StatusServiceUnavailable, cls.Status)
}

func TestClassifyDispatchError_SidecarOversizedBodyIsContextOverflowNotHMMUnavailable(t *testing.T) {
	err := fmt.Errorf("hmm: sidecar decide: %w", errors.Join(policy.ErrContextWindowExceeded, hmm.ErrHMMUnavailable))
	cls, ok := proxy.ClassifyDispatchError(err)

	require.True(t, ok)
	assert.Equal(t, ingress.DispatchErrorContextWindowExceeded, cls.Kind)
	assert.Equal(t, http.StatusBadRequest, cls.Status)
	assert.Equal(t, "context_length_exceeded", ingress.OpenAIErrorCode(cls.Kind))
	assert.False(t, cls.RetryAfter)
}

func TestClassifyDispatchError_ResponsesChatCompletionsBodyIs400ClientError(t *testing.T) {
	// ProxyOpenAIResponses' exact wrapping of the ingress rejection.
	err := fmt.Errorf("translate responses request: %w", translate.ErrResponsesChatCompletionsBody)

	cls, ok := proxy.ClassifyDispatchError(err)

	require.True(t, ok, "a Chat Completions body on the Responses surface must be classified")
	assert.Equal(t, ingress.DispatchErrorResponsesChatCompletionsBody, cls.Kind)
	assert.Equal(t, http.StatusBadRequest, cls.Status)
	assert.Contains(t, cls.Message, "moved to 'input'")
	assert.True(t, cls.Kind.IsClientError(), "the caller sent the wrong wire format; not an upstream failure")
}

func TestClassifyDispatchError_QwenWarmingIsActionable(t *testing.T) {
	classification, found := proxy.ClassifyDispatchError(fmt.Errorf("route: %w: %w", policy.ErrClassifierWarming, hmm.ErrHMMUnavailable))
	require.True(t, found)
	assert.Equal(t, http.StatusServiceUnavailable, classification.Status)
	assert.Equal(t, "Qwen classifier is warming; run wv router prepare-model weave-qwen-20261008-0001v2 before retrying", classification.Message)
	assert.True(t, classification.RetryAfter)
}

func TestClassifyDispatchError_PassthroughModelUnknownOutsideRoutingPolicyIsNeutral(t *testing.T) {
	cls, ok := proxy.ClassifyDispatchError(&proxy.PassthroughModelUnknownError{Model: "auto"})

	require.True(t, ok)
	assert.NotContains(t, cls.Message, "as-is", "an experiment subject must not learn the request skipped routing")
	assert.NotContains(t, cls.Message, "passthrough")
	assert.NotContains(t, cls.Message, "routing")
}
