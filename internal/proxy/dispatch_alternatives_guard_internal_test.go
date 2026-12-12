package proxy

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"weave-os/router/internal/auth"
	"weave-os/router/internal/billing"
	"weave-os/router/internal/credentials"
	"weave-os/router/internal/dispatch"
	"weave-os/router/internal/inference"
	"weave-os/router/internal/providers"
	"weave-os/router/internal/requestcontext"
	"weave-os/router/internal/router"
	"weave-os/router/internal/router/candidates"
	"weave-os/router/internal/router/catalog"
	"weave-os/router/internal/router/eligibility"
	"weave-os/router/internal/router/policy"
	"weave-os/router/internal/subscriptions"
	"weave-os/router/internal/subscriptions/entitlement"
	"weave-os/router/internal/translate"
)

type alternativesUpstreamErrorCase struct {
	name           string
	primaryErr     *providers.UpstreamErrorResponse
	creditsDenied  bool
	deferFlush     bool
	wantAltCalls   int
	wantFlushed    bool
	wantErrStatus  int
	wantErrMessage string
}

func TestDispatchAlternativesStopsOnNonRetryableUpstreamErrors(t *testing.T) {
	cases := []alternativesUpstreamErrorCase{
		{
			name:           "400 invalid request does not jump to alternative or retry paid API",
			primaryErr:     &providers.UpstreamErrorResponse{Status: http.StatusBadRequest, Body: []byte(`{"error":{"type":"invalid_request_error","message":"invalid tool schema"}}`)},
			wantFlushed:    true,
			wantErrStatus:  http.StatusBadRequest,
			wantErrMessage: "invalid tool schema",
		},
		{
			name:           "400 invalid request with paid fallback forbidden is not swallowed as pool exhausted",
			primaryErr:     &providers.UpstreamErrorResponse{Status: http.StatusBadRequest, Body: []byte(`{"error":{"type":"invalid_request_error","message":"invalid tool schema"}}`)},
			creditsDenied:  true,
			wantFlushed:    true,
			wantErrStatus:  http.StatusBadRequest,
			wantErrMessage: "invalid tool schema",
		},
		{
			name:           "400 context window exceeded stops immediately without trying alternative",
			primaryErr:     &providers.UpstreamErrorResponse{Status: http.StatusBadRequest, Body: []byte(`{"error":{"type":"invalid_request_error","message":"prompt is too long: 210000 tokens > 200000 maximum"}}`)},
			creditsDenied:  true,
			wantFlushed:    false,
			wantErrStatus:  http.StatusBadRequest,
			wantErrMessage: "prompt is too long",
		},
		{
			name:           "400 content policy rejection stops immediately without trying alternative",
			primaryErr:     &providers.UpstreamErrorResponse{Status: http.StatusBadRequest, Body: []byte(`{"error":{"type":"invalid_request_error","code":"content_policy_violation","message":"Output blocked by content filtering policy"}}`)},
			creditsDenied:  true,
			wantFlushed:    true,
			wantErrStatus:  http.StatusBadRequest,
			wantErrMessage: "content filtering policy",
		},
		{
			name:           "400 invalid request respects DeferFlushOnExhaustion",
			primaryErr:     &providers.UpstreamErrorResponse{Status: http.StatusBadRequest, Body: []byte(`{"error":{"type":"invalid_request_error","message":"bad parameter"}}`)},
			deferFlush:     true,
			wantFlushed:    false,
			wantErrStatus:  http.StatusBadRequest,
			wantErrMessage: "bad parameter",
		},
		{
			name:           "403 Anthropic non-credential content policy stops without trying Codex alternative",
			primaryErr:     &providers.UpstreamErrorResponse{Status: http.StatusForbidden, Body: []byte(`{"type":"error","error":{"type":"invalid_request_error","message":"content policy blocked"}}`)},
			creditsDenied:  true,
			wantFlushed:    true,
			wantErrStatus:  http.StatusForbidden,
			wantErrMessage: "content policy blocked",
		},
		{
			name:         "401 Anthropic OAuth authentication error tries subscription alternative",
			primaryErr:   &providers.UpstreamErrorResponse{Status: http.StatusUnauthorized, Body: []byte(`{"type":"error","error":{"type":"authentication_error","message":"invalid token"}}`)},
			wantAltCalls: 1,
		},
		{
			name:         "404 upstream model not found tries subscription alternative",
			primaryErr:   &providers.UpstreamErrorResponse{Status: http.StatusNotFound, Body: []byte(`{"error":{"type":"not_found_error","message":"model missing"}}`)},
			wantAltCalls: 1,
		},
		{
			name:         "402 upstream billing blocked tries subscription alternative",
			primaryErr:   &providers.UpstreamErrorResponse{Status: http.StatusPaymentRequired, Body: []byte(`{"error":{"message":"billing blocked"}}`)},
			wantAltCalls: 1,
		},
		{
			name:         "429 rate limit still tries subscription alternative",
			primaryErr:   &providers.UpstreamErrorResponse{Status: http.StatusTooManyRequests, Body: []byte(`{"error":{"type":"rate_limit_error","message":"rate limited"}}`)},
			wantAltCalls: 1,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			runAlternativesUpstreamErrorCase(t, tc)
		})
	}
}

func runAlternativesUpstreamErrorCase(t *testing.T, tc alternativesUpstreamErrorCase) {
	t.Helper()
	const callerClaudeToken = "sk-ant-oat01-synthetic-claude-caller"
	model := catalog.ModelIDClaudeOpus48.String()
	claude := &bypassFakeProvider{proxyErr: tc.primaryErr}
	codex := &bypassFakeProvider{respBody: "codex answer"}
	leaser := &scriptedSubscriptionLeaser{leases: []subscriptions.Lease{
		{AccountID: "synthetic-codex-seat", AccessToken: "synthetic-codex-seat"},
	}}
	svc := newServiceWithProviders(t, map[string]providers.Client{
		providers.ProviderAnthropic: claude,
		providers.ProviderOpenAI:    codex,
	}).WithManagedSubscriptions(leaser).WithDeploymentKeyedProviders(map[string]struct{}{
		providers.ProviderAnthropic: {},
		providers.ProviderOpenAI:    {},
	})

	ctx := credentials.WithManagedSubscriptionCandidates(context.Background(), []*auth.SubscriptionAccount{
		{ID: "synthetic-codex-seat", Provider: auth.SubscriptionProviderCodex, Enabled: true, State: auth.SubscriptionAccountStateActive},
	})
	if tc.creditsDenied {
		ctx = billing.WithWeaveCreditsDenied(ctx)
	}
	headers := http.Header{}
	headers.Set("Authorization", "Bearer "+callerClaudeToken)
	ctx = svc.resolveCredentials(ctx, providers.ProviderAnthropic, model, headers)

	recorder := httptest.NewRecorder()
	buffer := newPreludeBuffer(recorder)
	in := plannedInputs(t.Context(), recorder, buffer, []catalog.ProviderBinding{{Provider: providers.ProviderAnthropic}}, nil)
	in.InitialDecision = router.Decision{Provider: providers.ProviderAnthropic, Model: model}
	in.SubscriptionStateHeaders = headers
	in.Alternatives = []router.Decision{{Provider: providers.ProviderOpenAI, Model: codexCoveredModel}}
	in.BuildAlternative = func(router.Decision) (dispatch.UpstreamAttempt, error) { return in.Attempt, nil }
	in.FlushErr = flushBufferedIfPresent
	in.DeferFlushOnExhaustion = tc.deferFlush

	_, err := fallbackFor(svc).Dispatch(ctx, in)

	if tc.wantAltCalls > 0 {
		require.NoError(t, err)
		assert.Positive(t, claude.dispatches)
		assert.Equal(t, tc.wantAltCalls, codex.dispatches)
		assert.Contains(t, recorder.Body.String(), "codex answer")
		return
	}

	require.Error(t, err)
	require.NotErrorIs(t, err, credentials.ErrSubscriptionPoolExhausted)
	var upstream *providers.UpstreamErrorResponse
	require.ErrorAs(t, err, &upstream)
	assert.Equal(t, tc.wantErrStatus, upstream.Status)
	assert.Contains(t, string(upstream.Body), tc.wantErrMessage)
	assert.Equal(t, 1, claude.dispatches, "must not retry on paid API credits after non-retryable 4xx")
	assert.Zero(t, codex.dispatches, "must not jump to another vendor alternative after non-retryable 4xx")
	if tc.wantFlushed {
		assert.Equal(t, tc.wantErrStatus, recorder.Code)
		assert.Contains(t, recorder.Body.String(), tc.wantErrMessage)
	} else {
		assert.Empty(t, recorder.Body.String())
	}
}

func TestDispatchAlternativesDoesNotRetryPaidAPIWhenAlternativeUnavailable(t *testing.T) {
	const callerClaudeToken = "sk-ant-oat01-synthetic-claude-caller"
	model := catalog.ModelIDClaudeOpus48.String()
	primaryErr := &providers.UpstreamErrorResponse{Status: http.StatusBadRequest, Body: []byte(`{"error":{"type":"invalid_request_error","message":"invalid schema"}}`)}
	claude := &bypassFakeProvider{proxyErr: primaryErr}
	codex := &bypassFakeProvider{proxyErr: &providers.UpstreamErrorResponse{Status: http.StatusServiceUnavailable}}
	svc := newServiceWithProviders(t, map[string]providers.Client{
		providers.ProviderAnthropic: claude,
		providers.ProviderOpenAI:    codex,
	}).WithDeploymentKeyedProviders(map[string]struct{}{
		providers.ProviderAnthropic: {},
		providers.ProviderOpenAI:    {},
	})

	headers := http.Header{}
	headers.Set("Authorization", "Bearer "+callerClaudeToken)
	ctx := svc.resolveCredentials(context.Background(), providers.ProviderAnthropic, model, headers)

	recorder := httptest.NewRecorder()
	buffer := newPreludeBuffer(recorder)
	in := plannedInputs(t.Context(), recorder, buffer, []catalog.ProviderBinding{{Provider: providers.ProviderAnthropic}}, nil)
	in.InitialDecision = router.Decision{Provider: providers.ProviderAnthropic, Model: model}
	in.SubscriptionStateHeaders = headers
	in.Alternatives = []router.Decision{{Provider: providers.ProviderOpenAI, Model: codexCoveredModel}}
	in.BuildAlternative = func(router.Decision) (dispatch.UpstreamAttempt, error) { return in.Attempt, nil }
	in.FlushErr = flushBufferedIfPresent

	_, err := fallbackFor(svc).Dispatch(ctx, in)

	var upstream *providers.UpstreamErrorResponse
	require.ErrorAs(t, err, &upstream)
	assert.Equal(t, http.StatusBadRequest, upstream.Status)
	assert.Equal(t, 1, claude.dispatches, "must not retry the primary target with paid API credits")
	assert.Zero(t, codex.dispatches)
}

func TestDispatchAlternativesStopsOnExplicitRefusals(t *testing.T) {
	model := catalog.ModelIDClaudeOpus48.String()

	t.Run("ClaudeEnterpriseRefusal stops without trying Codex alternative", func(t *testing.T) {
		claude := &bypassFakeProvider{respBody: "claude answer"}
		codex := &bypassFakeProvider{respBody: "codex answer"}
		svc := newServiceWithProviders(t, map[string]providers.Client{
			providers.ProviderAnthropic: claude,
			providers.ProviderOpenAI:    codex,
		}).WithDeploymentKeyedProviders(map[string]struct{}{
			providers.ProviderAnthropic: {},
			providers.ProviderOpenAI:    {},
		})

		ctx := enterpriseOnlyContext(billing.WithWeaveCreditsDenied(context.Background()))
		ctx = credentials.WithManagedSubscriptionCandidates(ctx, []*auth.SubscriptionAccount{
			{ID: "synthetic-claude-seat", Provider: auth.SubscriptionProviderClaude, Enabled: true, State: auth.SubscriptionAccountStateActive},
		})
		ctx = context.WithValue(ctx, credentials.OpenAISubscriptionContextKey{}, "synthetic-codex-token")
		recorder := httptest.NewRecorder()
		buffer := newPreludeBuffer(recorder)
		in := plannedInputs(t.Context(), recorder, buffer, []catalog.ProviderBinding{{Provider: providers.ProviderAnthropic}}, nil)
		in.InitialDecision = router.Decision{Provider: providers.ProviderAnthropic, Model: model}
		in.Alternatives = []router.Decision{{Provider: providers.ProviderOpenAI, Model: codexCoveredModel}}
		in.BuildAlternative = func(router.Decision) (dispatch.UpstreamAttempt, error) { return in.Attempt, nil }

		_, err := fallbackFor(svc).Dispatch(ctx, in)

		require.ErrorIs(t, err, credentials.ErrClaudeEnterpriseSubscriptionUnavailable)
		require.NotErrorIs(t, err, credentials.ErrSubscriptionPoolExhausted)
		assert.Zero(t, claude.dispatches)
		assert.Zero(t, codex.dispatches)
	})

	t.Run("ProductEligibilityRefusal stops without trying alternative", func(t *testing.T) {
		claude := &bypassFakeProvider{respBody: "claude answer"}
		codex := &bypassFakeProvider{respBody: "codex answer"}
		leaser := &scriptedSubscriptionLeaser{leases: []subscriptions.Lease{
			{AccountID: "synthetic-codex-seat", AccessToken: "synthetic-codex-seat"},
		}}
		svc := newServiceWithProviders(t, map[string]providers.Client{
			providers.ProviderAnthropic: claude,
			providers.ProviderOpenAI:    codex,
		}).WithManagedSubscriptions(leaser)

		ctx := entitlement.WithProductScope(billing.WithSubscriptionOnly(context.Background(), billing.SubscriptionOnlyCreditsDepleted), entitlement.PlanMax)
		ctx = credentials.WithManagedSubscriptionCandidates(ctx, []*auth.SubscriptionAccount{
			{ID: "synthetic-codex-seat", Provider: auth.SubscriptionProviderCodex, Enabled: true, State: auth.SubscriptionAccountStateActive},
		})
		recorder := httptest.NewRecorder()
		buffer := newPreludeBuffer(recorder)
		in := plannedInputs(t.Context(), recorder, buffer, []catalog.ProviderBinding{{Provider: providers.ProviderAnthropic}}, nil)
		in.InitialDecision = router.Decision{Provider: providers.ProviderAnthropic, Model: model}
		in.Alternatives = []router.Decision{{Provider: providers.ProviderOpenAI, Model: codexCoveredModel}}
		in.BuildAlternative = func(router.Decision) (dispatch.UpstreamAttempt, error) { return in.Attempt, nil }

		_, err := fallbackFor(svc).Dispatch(ctx, in)

		require.ErrorIs(t, err, eligibility.ErrModelIneligible)
		require.NotErrorIs(t, err, credentials.ErrSubscriptionPoolExhausted)
		assert.Zero(t, claude.dispatches)
		assert.Zero(t, codex.dispatches)
	})
}

func TestSubscriptionCoverageMayTryAlternative(t *testing.T) {
	ctx := context.Background()
	depletedCtx := billing.WithSubscriptionOnly(ctx, billing.SubscriptionOnlyCreditsDepleted)
	anthropicTarget := router.Decision{Provider: providers.ProviderAnthropic, Model: catalog.ModelIDClaudeOpus48.String()}
	forcedAnthropicTarget := router.Decision{Provider: providers.ProviderAnthropic, Model: catalog.ModelIDClaudeOpus48.String(), Reason: router.ReasonUserForceModel}
	openaiTarget := router.Decision{Provider: providers.ProviderOpenAI, Model: codexCoveredModel}

	claudeOAuthCtx := context.WithValue(ctx, requestcontext.CredentialsContextKey{}, &requestcontext.Credentials{
		APIKey: []byte("sk-ant-oat01-synthetic"),
		OAuth:  true,
		Source: requestcontext.SourceSubscription,
	})
	codexOAuthCtx := context.WithValue(ctx, requestcontext.CredentialsContextKey{}, &requestcontext.Credentials{
		APIKey:    []byte(codexTestToken),
		AccountID: []byte(codexTestAccountID),
		OAuth:     true,
		Source:    requestcontext.SourceCodexSubscription,
	})
	forcedCreditsOffCtx := credentials.WithClientAppRefusalPaidFallback(billing.WithWeaveCreditsDenied(claudeOAuthCtx), forcedAnthropicTarget)
	forcedCreditsOnCtx := credentials.WithClientAppRefusalPaidFallback(claudeOAuthCtx, forcedAnthropicTarget)
	forcedConsentedCtx := credentials.WithClientAppRefusalPaidFallback(
		context.WithValue(billing.WithWeaveCreditsDenied(claudeOAuthCtx), requestcontext.APIKeyPaidFallbackOnSubscriptionRefusalContextKey{}, true),
		forcedAnthropicTarget,
	)
	refusal400 := &providers.UpstreamErrorResponse{Status: http.StatusBadRequest, Body: []byte(`{"error":{"type":"invalid_request_error","message":"Third-party apps require extra usage"}}`)}
	cov := subscriptionCoverage{}

	cases := []struct {
		name   string
		ctx    context.Context
		target router.Decision
		err    error
		want   bool
	}{
		{name: "nil error", ctx: ctx, target: anthropicTarget, err: nil, want: false},
		{name: "400 invalid request", ctx: ctx, target: anthropicTarget, err: &providers.UpstreamErrorResponse{Status: http.StatusBadRequest, Body: []byte(`{"error":{"type":"invalid_request_error","message":"bad param"}}`)}, want: false},
		{name: "400 context window exceeded", ctx: ctx, target: anthropicTarget, err: &providers.UpstreamErrorResponse{Status: http.StatusBadRequest, Body: []byte(`{"error":{"type":"invalid_request_error","message":"prompt is too long"}}`)}, want: false},
		{name: "400 content policy rejection", ctx: ctx, target: anthropicTarget, err: &providers.UpstreamErrorResponse{Status: http.StatusBadRequest, Body: []byte(`{"error":{"type":"invalid_request_error","code":"content_policy_violation"}}`)}, want: false},
		{name: "413 payload too large", ctx: ctx, target: anthropicTarget, err: &providers.UpstreamErrorResponse{Status: http.StatusRequestEntityTooLarge}, want: false},
		{name: "422 unprocessable entity", ctx: ctx, target: anthropicTarget, err: &providers.UpstreamErrorResponse{Status: http.StatusUnprocessableEntity}, want: false},
		{name: "flushed 404 already on wire", ctx: ctx, target: anthropicTarget, err: &providers.UpstreamStatusError{Status: http.StatusNotFound}, want: false},
		{name: "flushed 402 already on wire", ctx: ctx, target: anthropicTarget, err: &providers.UpstreamStatusError{Status: http.StatusPaymentRequired}, want: false},
		{name: "policy context window exceeded", ctx: ctx, target: anthropicTarget, err: policy.ErrContextWindowExceeded, want: false},
		{name: "policy no routable models", ctx: ctx, target: anthropicTarget, err: policy.ErrNoRoutableModels, want: false},
		{name: "policy no eligible arm", ctx: ctx, target: anthropicTarget, err: policy.ErrNoEligibleArm, want: false},
		{name: "router allowlist empties pool", ctx: ctx, target: anthropicTarget, err: router.ErrAllowlistEmptiesPool, want: false},
		{name: "Claude enterprise refusal bare", ctx: ctx, target: anthropicTarget, err: credentials.ClaudeEnterpriseRefusal(ctx), want: false},
		{name: "Claude enterprise refusal wrapped in Abort", ctx: ctx, target: anthropicTarget, err: dispatch.Abort{Err: credentials.ClaudeEnterpriseRefusal(depletedCtx)}, want: false},
		{name: "client app refusal joined with pool exhausted", ctx: ctx, target: anthropicTarget, err: errors.Join(credentials.SubscriptionClientAppRefusal(depletedCtx), credentials.ErrSubscriptionPoolExhausted), want: false},
		{name: "product eligibility refusal joined with lane refusal", ctx: ctx, target: anthropicTarget, err: credentials.ProductEligibilityRefusal(depletedCtx, eligibility.MaxOpenSourceOnly, catalog.ModelIDClaudeOpus48.String()), want: false},
		{name: "non-pool dispatch Abort", ctx: ctx, target: anthropicTarget, err: dispatch.Abort{Err: errors.New("explicit refusal")}, want: false},
		{name: "authorization denied", ctx: ctx, target: anthropicTarget, err: dispatch.ErrAuthorizationDenied, want: false},
		{name: "target mismatch", ctx: ctx, target: anthropicTarget, err: dispatch.ErrTargetMismatch, want: false},
		{name: "weave credits disabled", ctx: ctx, target: anthropicTarget, err: credentials.ErrWeaveCreditsDisabled, want: false},
		{name: "intrinsically incompatible translation", ctx: ctx, target: anthropicTarget, err: translate.ErrReasoningIncompatible, want: false},
		{name: "context canceled", ctx: ctx, target: anthropicTarget, err: context.Canceled, want: false},
		{name: "context deadline exceeded", ctx: ctx, target: anthropicTarget, err: context.DeadlineExceeded, want: false},
		{name: "Anthropic OAuth 403 non-credential content policy", ctx: claudeOAuthCtx, target: anthropicTarget, err: &providers.UpstreamErrorResponse{Status: http.StatusForbidden, Body: []byte(`{"error":{"type":"invalid_request_error","message":"content policy"}}`)}, want: false},
		{name: "Anthropic non-OAuth 401 authentication error", ctx: ctx, target: anthropicTarget, err: &providers.UpstreamErrorResponse{Status: http.StatusUnauthorized, Body: []byte(`{"error":{"type":"authentication_error"}}`)}, want: false},
		{name: "Anthropic non-OAuth 403 permission error", ctx: ctx, target: anthropicTarget, err: &providers.UpstreamErrorResponse{Status: http.StatusForbidden, Body: []byte(`{"error":{"type":"permission_error"}}`)}, want: false},
		{name: "Codex OAuth 403 non-credential policy rejection", ctx: codexOAuthCtx, target: openaiTarget, err: &providers.UpstreamErrorResponse{Status: http.StatusForbidden, Body: []byte(`{"error":{"type":"invalid_request_error","message":"model not allowed for this account"}}`)}, want: false},
		{name: "Codex OAuth 403 permission error", ctx: codexOAuthCtx, target: openaiTarget, err: &providers.UpstreamErrorResponse{Status: http.StatusForbidden, Body: []byte(`{"error":{"type":"permission_error","message":"resource denied"}}`)}, want: false},
		{name: "Codex OAuth 403 empty body", ctx: codexOAuthCtx, target: openaiTarget, err: &providers.UpstreamErrorResponse{Status: http.StatusForbidden}, want: false},
		{name: "OpenAI non-OAuth 401 token_revoked", ctx: ctx, target: openaiTarget, err: &providers.UpstreamErrorResponse{Status: http.StatusUnauthorized, Body: []byte(`{"error":{"code":"token_revoked"}}`)}, want: false},
		{name: "OpenAI non-OAuth 403 authentication_error", ctx: ctx, target: openaiTarget, err: &providers.UpstreamErrorResponse{Status: http.StatusForbidden, Body: []byte(`{"error":{"type":"authentication_error"}}`)}, want: false},
		{name: "forced Claude client-app refusal with credits off", ctx: forcedCreditsOffCtx, target: forcedAnthropicTarget, err: refusal400, want: false},
		{name: "OpenAI target does not match Anthropic client-app refusal", ctx: codexOAuthCtx, target: openaiTarget, err: refusal400, want: false},
		{name: "subscription pool exhausted", ctx: ctx, target: anthropicTarget, err: credentials.ErrSubscriptionPoolExhausted, want: true},
		{name: "subscription pool unavailable", ctx: ctx, target: anthropicTarget, err: credentials.ErrSubscriptionPoolUnavailable, want: true},
		{name: "pool abort", ctx: ctx, target: anthropicTarget, err: dispatch.Abort{Err: credentials.ErrSubscriptionPoolExhausted}, want: true},
		{name: "subscription lane refused", ctx: ctx, target: anthropicTarget, err: credentials.SubscriptionOnlyUnavailable(depletedCtx), want: true},
		{name: "429 rate limited", ctx: ctx, target: anthropicTarget, err: &providers.UpstreamErrorResponse{Status: http.StatusTooManyRequests}, want: true},
		{name: "503 service unavailable", ctx: ctx, target: anthropicTarget, err: &providers.UpstreamErrorResponse{Status: http.StatusServiceUnavailable}, want: true},
		{name: "404 generic buffered model not found", ctx: ctx, target: anthropicTarget, err: &providers.UpstreamErrorResponse{Status: http.StatusNotFound, Body: []byte(`{"error":{"type":"not_found_error","message":"resource missing"}}`)}, want: true},
		{name: "402 buffered provider billing blocked", ctx: ctx, target: anthropicTarget, err: &providers.UpstreamErrorResponse{Status: http.StatusPaymentRequired, Body: []byte(`{"error":{"message":"billing required"}}`)}, want: true},
		{name: "404 codex model not found", ctx: codexOAuthCtx, target: openaiTarget, err: &providers.UpstreamErrorResponse{Status: http.StatusNotFound, Body: []byte(`{"error":{"code":"model_not_found"}}`)}, want: true},
		{name: "404 anthropic model not found", ctx: claudeOAuthCtx, target: anthropicTarget, err: &providers.UpstreamErrorResponse{Status: http.StatusNotFound, Body: []byte(`{"error":{"type":"not_found_error","message":"model: claude-opus-4-8"}}`)}, want: true},
		{name: "401 Anthropic OAuth credential rejected", ctx: claudeOAuthCtx, target: anthropicTarget, err: &providers.UpstreamErrorResponse{Status: http.StatusUnauthorized, Body: []byte(`{"error":{"type":"authentication_error"}}`)}, want: true},
		{name: "403 Anthropic OAuth permission error", ctx: claudeOAuthCtx, target: anthropicTarget, err: &providers.UpstreamErrorResponse{Status: http.StatusForbidden, Body: []byte(`{"error":{"type":"permission_error"}}`)}, want: true},
		{name: "401 Codex OAuth token_revoked", ctx: codexOAuthCtx, target: openaiTarget, err: &providers.UpstreamErrorResponse{Status: http.StatusUnauthorized, Body: []byte(`{"error":{"code":"token_revoked"}}`)}, want: true},
		{name: "403 Codex OAuth authentication_error", ctx: codexOAuthCtx, target: openaiTarget, err: &providers.UpstreamErrorResponse{Status: http.StatusForbidden, Body: []byte(`{"error":{"type":"authentication_error"}}`)}, want: true},
		{name: "400 routed Anthropic third-party client app refused", ctx: claudeOAuthCtx, target: anthropicTarget, err: refusal400, want: true},
		{name: "400 forced Anthropic third-party refusal with credits allowed", ctx: forcedCreditsOnCtx, target: forcedAnthropicTarget, err: refusal400, want: true},
		{name: "400 forced Anthropic third-party refusal with explicit opt-in consent", ctx: forcedConsentedCtx, target: forcedAnthropicTarget, err: refusal400, want: true},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			assert.Equal(t, tc.want, cov.MayTryAlternative(tc.ctx, tc.target, tc.err))
		})
	}
}

type subscriptionStateModelsGuardCase struct {
	name            string
	buildErr        error
	proxyErr        error
	wantErrIs       error
	wantContinueTo  string
	wantCodexCalls  int
	wantClaudeCalls int
}

func TestDispatchSubscriptionStateModelsAlternativeGuard(t *testing.T) {
	flushed404 := &providers.UpstreamStatusError{Status: http.StatusNotFound}
	cases := []subscriptionStateModelsGuardCase{
		{
			name:      "policy ErrContextWindowExceeded stops without trying another model",
			buildErr:  policy.ErrContextWindowExceeded,
			wantErrIs: policy.ErrContextWindowExceeded,
		},
		{
			name:      "policy ErrNoRoutableModels stops without trying another model",
			buildErr:  policy.ErrNoRoutableModels,
			wantErrIs: policy.ErrNoRoutableModels,
		},
		{
			name:      "policy ErrNoEligibleArm stops without trying another model",
			buildErr:  policy.ErrNoEligibleArm,
			wantErrIs: policy.ErrNoEligibleArm,
		},
		{
			name:      "ErrSubscriptionClientAppRefused stops without trying another model",
			buildErr:  credentials.ErrSubscriptionClientAppRefused,
			wantErrIs: credentials.ErrSubscriptionClientAppRefused,
		},
		{
			name:            "joined pool error with ErrContextWindowExceeded stops without trying another model",
			proxyErr:        policy.ErrContextWindowExceeded,
			wantErrIs:       policy.ErrContextWindowExceeded,
			wantClaudeCalls: 1,
		},
		{
			name:            "flushed 404 stops without trying another model",
			proxyErr:        flushed404,
			wantErrIs:       flushed404,
			wantClaudeCalls: 1,
		},
		{
			name:            "generic buffered 404 model not found continues to next included target",
			proxyErr:        &providers.UpstreamErrorResponse{Status: http.StatusNotFound, Body: []byte(`{"error":{"type":"not_found_error","message":"resource missing"}}`)},
			wantContinueTo:  stateCodexModel,
			wantClaudeCalls: 1,
			wantCodexCalls:  1,
		},
		{
			name:            "generic buffered 402 provider billing blocked continues to next included target",
			proxyErr:        &providers.UpstreamErrorResponse{Status: http.StatusPaymentRequired, Body: []byte(`{"error":{"message":"billing blocked"}}`)},
			wantContinueTo:  stateCodexModel,
			wantClaudeCalls: 1,
			wantCodexCalls:  1,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			runSubscriptionStateModelsGuardCase(t, tc)
		})
	}
}

func runSubscriptionStateModelsGuardCase(t *testing.T, tc subscriptionStateModelsGuardCase) {
	t.Helper()
	claude := &fakeClient{name: providers.ProviderAnthropic, outcomes: []fakeOutcome{{err: tc.proxyErr}}}
	codex := &fakeClient{name: providers.ProviderOpenAI, outcomes: []fakeOutcome{{writeBytes: []byte("included Codex answer")}}}
	paid := &fakeClient{name: providers.ProviderOpenRouter, outcomes: []fakeOutcome{{writeBytes: []byte("cheap paid answer")}}}
	svc := withHMMPorts(NewService(stateModelRouter{}, dispatch.NewClients(map[string]providers.Client{
		providers.ProviderAnthropic:  claude,
		providers.ProviderOpenAI:     codex,
		providers.ProviderOpenRouter: paid,
	}), nil, nil, false, "", "", nil)).
		WithManagedSubscriptions(&stateModelLeaser{activeProviders: map[subscriptions.Provider]bool{
			subscriptions.ProviderClaude: true,
			subscriptions.ProviderCodex:  true,
		}}).
		WithDeploymentKeyedProviders(candidates.ModelSet([]string{
			providers.ProviderAnthropic,
			providers.ProviderOpenAI,
			providers.ProviderOpenRouter,
		}))

	ctx := context.WithValue(managedSubscriptionTestContext(), credentials.ManagedSubscriptionProvidersContextKey{}, map[auth.SubscriptionProvider]struct{}{
		auth.SubscriptionProviderClaude: {},
		auth.SubscriptionProviderCodex:  {},
	})
	ctx = context.WithValue(ctx, requestcontext.InstallationSubscriptionModelsWhenActiveContextKey{}, []string{stateClaudeModel, stateCodexModel})
	ctx = context.WithValue(ctx, requestcontext.InstallationSubscriptionModelsWhenInactiveContextKey{}, []string{statePaidModel})
	ctx = requestcontext.WithTurnFailures(ctx)

	req := router.Request{
		Candidates:       router.Candidates{AllowedModels: allowedModelsForRequest(ctx)},
		EnabledProviders: candidates.ModelSet([]string{providers.ProviderAnthropic, providers.ProviderOpenAI, providers.ProviderOpenRouter}),
	}
	rec := httptest.NewRecorder()
	buffer := newPreludeBuffer(rec)
	var winner router.Decision
	var attempted []string
	_, err := fallbackFor(svc).Dispatch(ctx, dispatch.FailoverInputs{
		Writer:                          rec,
		Prelude:                         buffer,
		SubscriptionStateRequest:        &req,
		SubscriptionStateWinnerProvider: new(string),
		InitialDecision:                 router.Decision{Model: stateClaudeModel, Provider: providers.ProviderAnthropic},
		Purpose:                         inference.PurposeAnthropicMessages,
		BuildAlternative: func(target router.Decision) (dispatch.UpstreamAttempt, error) {
			attempted = append(attempted, target.Model)
			if tc.buildErr != nil && target.Model == stateClaudeModel {
				return nil, tc.buildErr
			}
			return func(attemptCtx context.Context, decision router.Decision, client dispatch.Upstream) error {
				buffer.Seal()
				return client.Proxy(attemptCtx, decision, providers.PreparedRequest{}, buffer, httptest.NewRequestWithContext(attemptCtx, http.MethodPost, requestcontext.RoutePathMessages, nil))
			}, nil
		},
		OnAlternative: func(decision router.Decision) { winner = decision },
	})

	if tc.wantContinueTo != "" {
		require.NoError(t, err)
		assert.Equal(t, tc.wantContinueTo, winner.Model)
		assert.Equal(t, []string{stateClaudeModel, tc.wantContinueTo}, attempted)
		assert.Contains(t, rec.Body.String(), "included Codex answer")
	} else {
		require.ErrorIs(t, err, tc.wantErrIs)
		assert.Equal(t, []string{stateClaudeModel}, attempted)
	}
	assert.Equal(t, tc.wantClaudeCalls, claude.calls)
	assert.Equal(t, tc.wantCodexCalls, codex.calls)
	assert.Zero(t, paid.calls)
}
