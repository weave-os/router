package proxy

import (
	"context"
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
	"weave-os/router/internal/requestcontext"
	"weave-os/router/internal/router"
	"weave-os/router/internal/router/catalog"
	"weave-os/router/internal/subscriptions"
)

func TestDispatchAlternativesForcedManagedClientAppRefusal(t *testing.T) {
	t.Run("credits off returns 403 refusal without trying Codex or paid API", func(t *testing.T) {
		claude, codex, rec, err := runManagedClaudeClientAppCase(t, true)
		require.ErrorIs(t, err, credentials.ErrSubscriptionClientAppRefused)
		cls, ok := ClassifyDispatchError(err)
		require.True(t, ok)
		assert.Equal(t, http.StatusForbidden, cls.Status)
		assert.Equal(t, 1, claude.subDispatches)
		assert.Zero(t, claude.paidDispatches)
		assert.Zero(t, codex.dispatches)
		assert.Empty(t, rec.Body.String())
	})

	t.Run("credits allowed pays Claude API without switching to Codex", func(t *testing.T) {
		claude, codex, rec, err := runManagedClaudeClientAppCase(t, false)
		require.NoError(t, err)
		assert.Equal(t, 1, claude.subDispatches)
		assert.Equal(t, 1, claude.paidDispatches)
		assert.Zero(t, codex.dispatches)
		assert.Contains(t, rec.Body.String(), "paid claude")
	})
}

func runManagedClaudeClientAppCase(t *testing.T, creditsDenied bool) (*parityUpstream, *bypassFakeProvider, *httptest.ResponseRecorder, error) {
	t.Helper()
	model := catalog.ModelIDClaudeOpus48.String()
	refusal := &providers.UpstreamErrorResponse{Status: http.StatusBadRequest, Body: []byte(thirdPartyRefusalBody)}
	claude := &parityUpstream{subErr: refusal, okBody: "paid claude"}
	codex := &bypassFakeProvider{respBody: "codex answer"}
	leaser := &scriptedSubscriptionLeaser{leases: []subscriptions.Lease{
		{AccountID: "synthetic-claude-seat", AccessToken: "synthetic-claude-seat"},
		{AccountID: "synthetic-codex-seat", AccessToken: "synthetic-codex-seat"},
	}}
	svc := newServiceWithProviders(t, map[string]providers.Client{
		providers.ProviderAnthropic: claude,
		providers.ProviderOpenAI:    codex,
	}).WithManagedSubscriptions(leaser).WithDeploymentKeyedProviders(map[string]struct{}{
		providers.ProviderAnthropic: {},
		providers.ProviderOpenAI:    {},
	})

	ctx := credentials.WithManagedSubscriptionCandidates(managedSubscriptionTestContext(), []*auth.SubscriptionAccount{
		{ID: "synthetic-claude-seat", Provider: auth.SubscriptionProviderClaude, Enabled: true, State: auth.SubscriptionAccountStateActive},
		{ID: "synthetic-codex-seat", Provider: auth.SubscriptionProviderCodex, Enabled: true, State: auth.SubscriptionAccountStateActive},
	})
	if creditsDenied {
		ctx = billing.WithWeaveCreditsDenied(ctx)
	}
	ctx = clientAppContext(ctx, requestcontext.ClientAppOpencode)

	recorder := httptest.NewRecorder()
	buffer := newPreludeBuffer(recorder)
	in := plannedInputs(t.Context(), recorder, buffer, []catalog.ProviderBinding{{Provider: providers.ProviderAnthropic}}, nil)
	in.InitialDecision = router.Decision{Provider: providers.ProviderAnthropic, Model: model, Reason: router.ReasonUserForceModel}
	in.Alternatives = []router.Decision{{Provider: providers.ProviderOpenAI, Model: codexCoveredModel}}
	in.BuildAlternative = func(router.Decision) (dispatch.UpstreamAttempt, error) { return in.Attempt, nil }
	in.DeferFlushOnExhaustion = true

	_, err := fallbackFor(svc).Dispatch(ctx, in)
	return claude, codex, recorder, err
}

func TestDispatchAlternativesInboundClaudeClientAppRefusal(t *testing.T) {
	t.Run("forced inbound OAuth refusal with credits off stops without trying Codex or paid API", func(t *testing.T) {
		claude, codex, _, refusal, err := runInboundClaudeClientAppCase(t, router.ReasonUserForceModel)
		require.ErrorIs(t, err, refusal)
		require.NotErrorIs(t, err, credentials.ErrSubscriptionPoolExhausted)
		assert.Equal(t, 1, claude.dispatches)
		assert.Zero(t, codex.dispatches)
	})

	t.Run("routed inbound OAuth refusal with credits off still fails over to Codex subscription alternative", func(t *testing.T) {
		claude, codex, rec, _, err := runInboundClaudeClientAppCase(t, "")
		require.NoError(t, err)
		assert.Equal(t, 1, claude.dispatches)
		assert.Equal(t, 1, codex.dispatches)
		assert.Contains(t, rec.Body.String(), "codex answer")
	})
}

func runInboundClaudeClientAppCase(t *testing.T, reason string) (*bypassFakeProvider, *bypassFakeProvider, *httptest.ResponseRecorder, *providers.UpstreamErrorResponse, error) {
	t.Helper()
	const callerClaudeToken = "sk-ant-oat01-synthetic-claude-caller"
	model := catalog.ModelIDClaudeOpus48.String()
	refusal := &providers.UpstreamErrorResponse{Status: http.StatusBadRequest, Body: []byte(thirdPartyRefusalBody)}
	claude := &bypassFakeProvider{proxyErr: refusal}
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
	ctx = clientAppContext(billing.WithWeaveCreditsDenied(ctx), requestcontext.ClientAppOpencode)
	headers := http.Header{}
	headers.Set("Authorization", "Bearer "+callerClaudeToken)
	ctx = svc.resolveCredentials(ctx, providers.ProviderAnthropic, model, headers)

	recorder := httptest.NewRecorder()
	buffer := newPreludeBuffer(recorder)
	in := plannedInputs(t.Context(), recorder, buffer, []catalog.ProviderBinding{{Provider: providers.ProviderAnthropic}}, nil)
	in.InitialDecision = router.Decision{Provider: providers.ProviderAnthropic, Model: model, Reason: reason}
	in.SubscriptionStateHeaders = headers
	in.Alternatives = []router.Decision{{Provider: providers.ProviderOpenAI, Model: codexCoveredModel}}
	in.BuildAlternative = func(router.Decision) (dispatch.UpstreamAttempt, error) { return in.Attempt, nil }

	_, err := fallbackFor(svc).Dispatch(ctx, in)
	return claude, codex, recorder, refusal, err
}

type alternativesAuthErrorCase struct {
	name            string
	primaryProvider string
	primaryModel    string
	altProvider     string
	altModel        string
	primaryErr      *providers.UpstreamErrorResponse
	wantAltCalls    int
}

func TestDispatchAlternativesOAuthVsNonCredentialAuthErrors(t *testing.T) {
	claudeModel := catalog.ModelIDClaudeOpus48.String()
	cases := []alternativesAuthErrorCase{
		{
			name:            "Anthropic OAuth 403 content policy stops without trying Codex alternative",
			primaryProvider: providers.ProviderAnthropic,
			primaryModel:    claudeModel,
			altProvider:     providers.ProviderOpenAI,
			altModel:        codexCoveredModel,
			primaryErr:      &providers.UpstreamErrorResponse{Status: http.StatusForbidden, Body: []byte(`{"type":"error","error":{"type":"invalid_request_error","message":"content policy blocked"}}`)},
		},
		{
			name:            "Anthropic OAuth 403 forbidden error stops without trying Codex alternative",
			primaryProvider: providers.ProviderAnthropic,
			primaryModel:    claudeModel,
			altProvider:     providers.ProviderOpenAI,
			altModel:        codexCoveredModel,
			primaryErr:      &providers.UpstreamErrorResponse{Status: http.StatusForbidden, Body: []byte(`{"type":"error","error":{"type":"forbidden","message":"request blocked"}}`)},
		},
		{
			name:            "Anthropic OAuth 403 empty body stops without trying Codex alternative",
			primaryProvider: providers.ProviderAnthropic,
			primaryModel:    claudeModel,
			altProvider:     providers.ProviderOpenAI,
			altModel:        codexCoveredModel,
			primaryErr:      &providers.UpstreamErrorResponse{Status: http.StatusForbidden},
		},
		{
			name:            "Anthropic OAuth 401 non-JSON body stops without trying Codex alternative",
			primaryProvider: providers.ProviderAnthropic,
			primaryModel:    claudeModel,
			altProvider:     providers.ProviderOpenAI,
			altModel:        codexCoveredModel,
			primaryErr:      &providers.UpstreamErrorResponse{Status: http.StatusUnauthorized, Body: []byte(`unauthorized`)},
		},
		{
			name:            "Anthropic OAuth 403 permission_error tries Codex subscription alternative",
			primaryProvider: providers.ProviderAnthropic,
			primaryModel:    claudeModel,
			altProvider:     providers.ProviderOpenAI,
			altModel:        codexCoveredModel,
			primaryErr:      &providers.UpstreamErrorResponse{Status: http.StatusForbidden, Body: []byte(`{"type":"error","error":{"type":"permission_error","message":"OAuth not allowed"}}`)},
			wantAltCalls:    1,
		},
		{
			name:            "Codex OAuth 401 token_revoked tries Claude subscription alternative",
			primaryProvider: providers.ProviderOpenAI,
			primaryModel:    codexCoveredModel,
			altProvider:     providers.ProviderAnthropic,
			altModel:        claudeModel,
			primaryErr:      &providers.UpstreamErrorResponse{Status: http.StatusUnauthorized, Body: []byte(`{"error":{"code":"token_revoked","message":"Encountered invalidated oauth token for user, failing request"}}`)},
			wantAltCalls:    1,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			runAlternativesAuthErrorCase(t, tc)
		})
	}
}

func runAlternativesAuthErrorCase(t *testing.T, tc alternativesAuthErrorCase) {
	t.Helper()
	primary := &bypassFakeProvider{proxyErr: tc.primaryErr}
	alt := &bypassFakeProvider{respBody: "alternative answer"}
	altSubProvider := auth.SubscriptionProviderClaude
	if tc.altProvider == providers.ProviderOpenAI {
		altSubProvider = auth.SubscriptionProviderCodex
	}
	leaser := &scriptedSubscriptionLeaser{leases: []subscriptions.Lease{
		{AccountID: "synthetic-alt-seat", AccessToken: "synthetic-alt-seat"},
	}}
	svc := newServiceWithProviders(t, map[string]providers.Client{
		tc.primaryProvider: primary,
		tc.altProvider:     alt,
	}).WithManagedSubscriptions(leaser).WithDeploymentKeyedProviders(map[string]struct{}{
		tc.primaryProvider: {},
		tc.altProvider:     {},
	})

	ctx := credentials.WithManagedSubscriptionCandidates(billing.WithWeaveCreditsDenied(context.Background()), []*auth.SubscriptionAccount{
		{ID: "synthetic-alt-seat", Provider: altSubProvider, Enabled: true, State: auth.SubscriptionAccountStateActive},
	})
	headers := http.Header{}
	if tc.primaryProvider == providers.ProviderOpenAI {
		ctx = context.WithValue(ctx, credentials.OpenAISubscriptionContextKey{}, codexTestToken)
		ctx = context.WithValue(ctx, credentials.OpenAIAccountIDContextKey{}, codexTestAccountID)
		ctx = context.WithValue(ctx, requestcontext.InstallationIDContextKey{}, "11111111-1111-1111-1111-111111111111")
	} else {
		headers.Set("Authorization", "Bearer sk-ant-oat01-synthetic-claude-caller")
	}
	ctx = svc.resolveCredentials(ctx, tc.primaryProvider, tc.primaryModel, headers)

	recorder := httptest.NewRecorder()
	buffer := newPreludeBuffer(recorder)
	in := plannedInputs(t.Context(), recorder, buffer, []catalog.ProviderBinding{{Provider: tc.primaryProvider}}, nil)
	in.InitialDecision = router.Decision{Provider: tc.primaryProvider, Model: tc.primaryModel}
	in.SubscriptionStateHeaders = headers
	in.Alternatives = []router.Decision{{Provider: tc.altProvider, Model: tc.altModel}}
	in.BuildAlternative = func(router.Decision) (dispatch.UpstreamAttempt, error) { return in.Attempt, nil }

	_, err := fallbackFor(svc).Dispatch(ctx, in)

	if tc.wantAltCalls > 0 {
		require.NoError(t, err)
		assert.Equal(t, tc.wantAltCalls, alt.dispatches)
		assert.Contains(t, recorder.Body.String(), "alternative answer")
		return
	}
	require.ErrorIs(t, err, tc.primaryErr)
	require.NotErrorIs(t, err, credentials.ErrSubscriptionPoolExhausted)
	assert.Equal(t, 1, primary.dispatches)
	assert.Zero(t, alt.dispatches)
}
