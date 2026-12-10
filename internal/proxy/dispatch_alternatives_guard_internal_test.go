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
	"weave-os/router/internal/providers"
	"weave-os/router/internal/router"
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
	assert.NotErrorIs(t, err, credentials.ErrSubscriptionPoolExhausted)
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
		assert.Zero(t, recorder.Body.Len())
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
		assert.NotErrorIs(t, err, credentials.ErrSubscriptionPoolExhausted)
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
		assert.NotErrorIs(t, err, credentials.ErrSubscriptionPoolExhausted)
		assert.Zero(t, claude.dispatches)
		assert.Zero(t, codex.dispatches)
	})
}

func TestSubscriptionCoverageMayTryAlternative(t *testing.T) {
	ctx := context.Background()
	depletedCtx := billing.WithSubscriptionOnly(ctx, billing.SubscriptionOnlyCreditsDepleted)
	cov := subscriptionCoverage{}

	cases := []struct {
		name string
		err  error
		want bool
	}{
		{name: "nil error", err: nil, want: false},
		{name: "400 invalid request", err: &providers.UpstreamErrorResponse{Status: http.StatusBadRequest, Body: []byte(`{"error":{"type":"invalid_request_error","message":"bad param"}}`)}, want: false},
		{name: "400 context window exceeded", err: &providers.UpstreamErrorResponse{Status: http.StatusBadRequest, Body: []byte(`{"error":{"type":"invalid_request_error","message":"prompt is too long"}}`)}, want: false},
		{name: "400 content policy rejection", err: &providers.UpstreamErrorResponse{Status: http.StatusBadRequest, Body: []byte(`{"error":{"type":"invalid_request_error","code":"content_policy_violation"}}`)}, want: false},
		{name: "413 payload too large", err: &providers.UpstreamErrorResponse{Status: http.StatusRequestEntityTooLarge}, want: false},
		{name: "422 unprocessable entity", err: &providers.UpstreamErrorResponse{Status: http.StatusUnprocessableEntity}, want: false},
		{name: "404 non-model error", err: &providers.UpstreamErrorResponse{Status: http.StatusNotFound, Body: []byte(`{"error":{"type":"not_found_error","message":"resource missing"}}`)}, want: false},
		{name: "policy context window exceeded", err: policy.ErrContextWindowExceeded, want: false},
		{name: "policy no routable models", err: policy.ErrNoRoutableModels, want: false},
		{name: "router allowlist empties pool", err: router.ErrAllowlistEmptiesPool, want: false},
		{name: "Claude enterprise refusal bare", err: credentials.ClaudeEnterpriseRefusal(ctx), want: false},
		{name: "Claude enterprise refusal wrapped in Abort", err: dispatch.Abort{Err: credentials.ClaudeEnterpriseRefusal(depletedCtx)}, want: false},
		{name: "client app refusal joined with pool exhausted", err: errors.Join(credentials.SubscriptionClientAppRefusal(depletedCtx), credentials.ErrSubscriptionPoolExhausted), want: false},
		{name: "product eligibility refusal joined with lane refusal", err: credentials.ProductEligibilityRefusal(depletedCtx, eligibility.MaxOpenSourceOnly, catalog.ModelIDClaudeOpus48.String()), want: false},
		{name: "non-pool dispatch Abort", err: dispatch.Abort{Err: errors.New("explicit refusal")}, want: false},
		{name: "authorization denied", err: dispatch.ErrAuthorizationDenied, want: false},
		{name: "target mismatch", err: dispatch.ErrTargetMismatch, want: false},
		{name: "weave credits disabled", err: credentials.ErrWeaveCreditsDisabled, want: false},
		{name: "intrinsically incompatible translation", err: translate.ErrReasoningIncompatible, want: false},
		{name: "context canceled", err: context.Canceled, want: false},
		{name: "context deadline exceeded", err: context.DeadlineExceeded, want: false},
		{name: "subscription pool exhausted", err: credentials.ErrSubscriptionPoolExhausted, want: true},
		{name: "subscription pool unavailable", err: credentials.ErrSubscriptionPoolUnavailable, want: true},
		{name: "pool abort", err: dispatch.Abort{Err: credentials.ErrSubscriptionPoolExhausted}, want: true},
		{name: "subscription lane refused", err: credentials.SubscriptionOnlyUnavailable(depletedCtx), want: true},
		{name: "429 rate limited", err: &providers.UpstreamErrorResponse{Status: http.StatusTooManyRequests}, want: true},
		{name: "503 service unavailable", err: &providers.UpstreamErrorResponse{Status: http.StatusServiceUnavailable}, want: true},
		{name: "404 codex model not found", err: &providers.UpstreamErrorResponse{Status: http.StatusNotFound, Body: []byte(`{"error":{"code":"model_not_found"}}`)}, want: true},
		{name: "404 anthropic model not found", err: &providers.UpstreamErrorResponse{Status: http.StatusNotFound, Body: []byte(`{"error":{"type":"not_found_error","message":"model: claude-opus-4-8"}}`)}, want: true},
		{name: "401 OAuth credential rejected", err: &providers.UpstreamErrorResponse{Status: http.StatusUnauthorized, Body: []byte(`{"error":{"type":"authentication_error"}}`)}, want: true},
		{name: "400 Anthropic third-party client app refused", err: &providers.UpstreamErrorResponse{Status: http.StatusBadRequest, Body: []byte(`{"error":{"type":"invalid_request_error","message":"Third-party apps require extra usage"}}`)}, want: true},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			assert.Equal(t, tc.want, cov.MayTryAlternative(ctx, tc.err))
		})
	}
}
