package proxy

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"weave-os/router/internal/auth"
	"weave-os/router/internal/credentials"
	"weave-os/router/internal/credentials/usage"
	"weave-os/router/internal/dispatch"
	"weave-os/router/internal/flags"
	"weave-os/router/internal/providers"
	"weave-os/router/internal/providers/anthropic"
	"weave-os/router/internal/requestcontext"
	"weave-os/router/internal/router"
	"weave-os/router/internal/router/catalog"
	"weave-os/router/internal/router/turntype"
	"weave-os/router/internal/subscriptions"
)

func TestAnthropicBYOKDispatchIgnoresSubscriptionState(t *testing.T) {
	const oauthToken = "sk-ant-oat01-synthetic-subscription"
	for _, tc := range []struct {
		name              string
		inbound           bool
		managed           bool
		enrollmentUnknown bool
		overage           bool
		credentialErr     error
		upstreamErr       error
	}{
		{name: "cold direct OAuth"},
		{name: "cold inbound OAuth", inbound: true},
		{name: "observed paid overage", overage: true},
		{name: "linked subscription", managed: true},
		{name: "unknown enrollment", enrollmentUnknown: true},
		{name: "BYOK rejected", managed: true, upstreamErr: &providers.UpstreamErrorResponse{Status: http.StatusUnauthorized}},
		{name: "BYOK credential unavailable", credentialErr: errors.New("synthetic credential unavailable")},
	} {
		t.Run(tc.name, func(t *testing.T) {
			upstream := &bypassFakeProvider{proxyErr: tc.upstreamErr}
			leaser := &scriptedSubscriptionLeaser{leases: []subscriptions.Lease{{AccountID: "synthetic-seat", AccessToken: oauthToken}}}
			svc := newServiceWithProviders(t, map[string]providers.Client{providers.ProviderAnthropic: upstream}).WithManagedSubscriptions(leaser)
			observer := usage.NewObserver([]byte("synthetic-salt"), time.Minute, time.Now)
			if tc.overage {
				observer.Record(observer.Key([]byte(oauthToken)), usage.Snapshot{OverageInUse: true})
			}
			svc.WithUsageObserver(observer)
			byok := &auth.ExternalAPIKey{Provider: providers.ProviderAnthropic, FundingPriority: auth.FundingPriorityKeyFirst, Plaintext: []byte("synthetic-byok"), CredentialError: tc.credentialErr}
			if tc.credentialErr != nil {
				byok.Plaintext = nil
			}
			ctx := context.WithValue(context.Background(), credentials.ExternalAPIKeysContextKey{}, []*auth.ExternalAPIKey{byok})
			headers := http.Header{}
			if tc.inbound {
				headers.Set("Authorization", "Bearer "+oauthToken)
			} else {
				ctx = context.WithValue(ctx, credentials.AnthropicSubscriptionContextKey{}, oauthToken)
			}
			if tc.managed {
				ctx = credentials.WithManagedSubscriptionCandidates(ctx, []*auth.SubscriptionAccount{{ID: "synthetic-seat", Provider: auth.SubscriptionProviderClaude, Enabled: true, State: auth.SubscriptionAccountStateUnknown}})
			}
			if tc.enrollmentUnknown {
				ctx = context.WithValue(ctx, credentials.ManagedSubscriptionEnrollmentUnavailableContextKey{}, true)
			}
			model := catalog.ModelIDClaudeOpus48.String()
			ctx = svc.resolveCredentials(ctx, providers.ProviderAnthropic, model, headers)
			recorder := httptest.NewRecorder()
			buffer := newPreludeBuffer(recorder)
			in := plannedInputs(t.Context(), recorder, buffer, []catalog.ProviderBinding{{Provider: providers.ProviderAnthropic}}, nil)
			in.InitialDecision = router.Decision{Provider: providers.ProviderAnthropic, Model: model}
			in.SubscriptionStateHeaders = headers
			_, err := fallbackFor(svc).Dispatch(ctx, in)
			if tc.upstreamErr != nil {
				require.ErrorIs(t, err, tc.upstreamErr)
			} else {
				require.NoError(t, err)
			}
			require.Equal(t, 1, upstream.dispatches)
			creds := credentials.CredentialsFromContext(upstream.capturedCtx)
			require.NotNil(t, creds)
			require.Equal(t, requestcontext.SourceBYOK, creds.Source)
			require.False(t, creds.OAuth)
			require.Equal(t, byok.Plaintext, creds.APIKey)
			require.Equal(t, tc.credentialErr, creds.CredentialError)
			require.Empty(t, leaser.providers, "BYOK must not probe a linked subscription or fall back to one")
		})
	}
}

func TestAnthropicBYOKDisablesSubscriptionBypass(t *testing.T) {
	const oauthToken = "sk-ant-oat01-synthetic-subscription"
	for _, inbound := range []bool{false, true} {
		t.Run(map[bool]string{false: "direct", true: "inbound"}[inbound], func(t *testing.T) {
			svc := newServiceWithProviders(t, nil).WithUsageObserver(usage.NewObserver([]byte("synthetic-salt"), time.Minute, time.Now))
			ctx := context.WithValue(context.Background(), credentials.ExternalAPIKeysContextKey{}, []*auth.ExternalAPIKey{{Provider: providers.ProviderAnthropic, FundingPriority: auth.FundingPriorityKeyFirst, Plaintext: []byte("synthetic-byok")}})
			ctx = context.WithValue(ctx, requestcontext.InstallationUsageBypassContextKey{}, requestcontext.UsageBypassConfig{Enabled: true})
			headers := http.Header{}
			if inbound {
				headers.Set("Authorization", "Bearer "+oauthToken)
			} else {
				ctx = context.WithValue(ctx, credentials.AnthropicSubscriptionContextKey{}, oauthToken)
			}
			req := router.Request{RequestedModel: catalog.ModelIDClaudeOpus48.String()}
			for _, turn := range []turntype.TurnType{turntype.MainLoop, turntype.Classifier} {
				_, engaged := svc.usageBypassDecision(ctx, headers, req, nil, turn)
				require.False(t, engaged, "subscription bypass must not relabel BYOK traffic as subscription-funded")
			}
			require.NotContains(t, subscriptionProvidersForRequest(ctx), providers.ProviderAnthropic)
			require.False(t, credentials.PickedModelOnOwnPlan(credentials.FundOnOwnPlan(ctx, providers.ProviderAnthropic)))
		})
	}
}

func TestAnthropicBYOKHTTPNeverProbesOAuth(t *testing.T) {
	for _, status := range []int{http.StatusOK, http.StatusUnauthorized} {
		t.Run(http.StatusText(status), func(t *testing.T) {
			requests := make(chan http.Header, 2)
			upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				requests <- r.Header.Clone()
				w.Header().Set("Content-Type", "application/json")
				w.WriteHeader(status)
				if status == http.StatusUnauthorized {
					_, _ = w.Write([]byte(`{"type":"error","error":{"type":"authentication_error","message":"synthetic rejection"}}`))
					return
				}
				_, _ = w.Write([]byte(`{"id":"synthetic","type":"message","role":"assistant","content":[{"type":"text","text":"synthetic answer"}],"stop_reason":"end_turn","usage":{"input_tokens":1,"output_tokens":1}}`))
			}))
			defer upstream.Close()
			model := catalog.ModelIDClaudeOpus48.String()
			leaser := &scriptedSubscriptionLeaser{leases: []subscriptions.Lease{{AccountID: "synthetic-seat", AccessToken: "sk-ant-oat01-linked"}}}
			svc := withHMMPorts(NewService(staticRouter{decision: router.Decision{Provider: providers.ProviderAnthropic, Model: model}}, dispatch.NewClients(map[string]providers.Client{
				providers.ProviderAnthropic: anthropic.NewClient("synthetic-deployment-key", upstream.URL),
			}), nil, nil, false, "", "", nil)).
				WithManagedSubscriptions(leaser)
			ctx := context.WithValue(context.Background(), credentials.ExternalAPIKeysContextKey{}, []*auth.ExternalAPIKey{{Provider: providers.ProviderAnthropic, FundingPriority: auth.FundingPriorityKeyFirst, Plaintext: []byte("synthetic-byok")}})
			ctx = credentials.WithManagedSubscriptionCandidates(ctx, []*auth.SubscriptionAccount{{ID: "synthetic-seat", Provider: auth.SubscriptionProviderClaude, Enabled: true, State: auth.SubscriptionAccountStateUnknown}})
			ctx = context.WithValue(ctx, requestcontext.InstallationUsageBypassContextKey{}, requestcontext.UsageBypassConfig{Enabled: true})
			body := `{"model":"` + model + `","max_tokens":32,"messages":[{"role":"user","content":"synthetic task"}]}`
			for _, token := range []string{"sk-ant-oat01-original", "sk-ant-oat01-refreshed"} {
				svc.WithUsageObserver(usage.NewObserver([]byte("synthetic-salt"), time.Minute, time.Now))
				request := httptest.NewRequestWithContext(t.Context(), http.MethodPost, requestcontext.RoutePathMessages, strings.NewReader(body))
				request.Header.Set("Authorization", "Bearer "+token)
				recorder := httptest.NewRecorder()
				err := svc.ProxyMessages(ctx, []byte(body), recorder, request)
				if status == http.StatusUnauthorized {
					require.Error(t, err)
				} else {
					require.NoError(t, err)
					require.Contains(t, recorder.Body.String(), "synthetic answer")
				}
				headers := <-requests
				require.Equal(t, "synthetic-byok", headers.Get("x-api-key"))
				require.Empty(t, headers.Get("Authorization"))
				require.Empty(t, requests, "a BYOK rejection must not retry on OAuth")
				require.Empty(t, leaser.providers)
			}
		})
	}
}

func TestAnthropicBYOKDoesNotAuthorizeGatewayBindings(t *testing.T) {
	svc := newServiceWithProviders(t, nil)
	ctx := credentials.WithManagedSubscriptionCandidates(context.Background(), []*auth.SubscriptionAccount{{ID: "synthetic-seat", Provider: auth.SubscriptionProviderClaude, Enabled: true, State: auth.SubscriptionAccountStateUnknown}})
	ctx = context.WithValue(ctx, credentials.ExternalAPIKeysContextKey{}, []*auth.ExternalAPIKey{{Provider: providers.ProviderAnthropic, FundingPriority: auth.FundingPriorityKeyFirst, Plaintext: []byte("synthetic-byok")}})
	model := catalog.ModelIDClaudeOpus48.String()
	require.NoError(t, svc.subscriptionAPIAuthorization(ctx, providers.ProviderAnthropic, model))
	require.ErrorIs(t, svc.subscriptionAPIAuthorization(ctx, providers.ProviderOpenRouter, model), credentials.ErrSubscriptionPoolUnavailable,
		"a native Anthropic key must not authorize spending through a different provider")
}

func TestPlanFirstAnthropicBYOKKeepsCallerLoginAcrossAlternatives(t *testing.T) {
	const callerLogin = "sk-ant-oat01-synthetic-caller-login"
	for _, tc := range []struct {
		name       string
		enterprise bool
	}{
		{name: "personal plan"},
		{name: "verified enterprise plan", enterprise: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			claude := &bypassFakeProvider{respBody: "claude answer"}
			codex := &bypassFakeProvider{respBody: "codex answer"}
			leaser := &scriptedSubscriptionLeaser{leases: []subscriptions.Lease{{AccountID: "synthetic-codex-seat", AccessToken: "synthetic-codex-seat"}}}
			svc := newServiceWithProviders(t, map[string]providers.Client{providers.ProviderAnthropic: claude, providers.ProviderOpenAI: codex}).WithManagedSubscriptions(leaser)
			byok := &auth.ExternalAPIKey{Provider: providers.ProviderAnthropic, FundingPriority: auth.FundingPriorityPlanFirst, Plaintext: []byte("synthetic-byok")}
			ctx := context.WithValue(context.Background(), credentials.ExternalAPIKeysContextKey{}, []*auth.ExternalAPIKey{byok})
			ctx = credentials.WithManagedSubscriptionCandidates(ctx, []*auth.SubscriptionAccount{{ID: "synthetic-codex-seat", Provider: auth.SubscriptionProviderCodex, Enabled: true, State: auth.SubscriptionAccountStateUnknown}})
			if tc.enterprise {
				ctx = enterpriseOnlyContext(ctx)
				require.True(t, credentials.ClaudeEnterpriseOnly(ctx), "a plan_first key keeps enterprise-only billing in play")
			}
			headers := http.Header{}
			headers.Set("Authorization", "Bearer "+callerLogin)
			model := catalog.ModelIDClaudeOpus48.String()
			ctx = svc.resolveCredentials(ctx, providers.ProviderAnthropic, model, headers)

			recorder := httptest.NewRecorder()
			buffer := newPreludeBuffer(recorder)
			in := plannedInputs(t.Context(), recorder, buffer, []catalog.ProviderBinding{{Provider: providers.ProviderAnthropic}}, nil)
			in.InitialDecision = router.Decision{Provider: providers.ProviderAnthropic, Model: model}
			in.SubscriptionStateHeaders = headers
			in.Alternatives = []router.Decision{{Provider: providers.ProviderOpenAI, Model: codexCoveredModel}}
			in.BuildAlternative = func(router.Decision) (dispatch.UpstreamAttempt, error) { return in.Attempt, nil }
			_, err := fallbackFor(svc).Dispatch(ctx, in)

			require.NoError(t, err)
			require.Equal(t, 1, claude.dispatches, "the caller's own Claude login must serve before any alternative")
			require.Zero(t, codex.dispatches, "a linked Codex seat rescues only after the caller's Claude plan is exhausted")
			creds := credentials.CredentialsFromContext(claude.capturedCtx)
			require.NotNil(t, creds)
			require.True(t, creds.OAuth, "a plan_first key must not displace the caller's login")
			require.NotEqual(t, requestcontext.SourceBYOK, creds.Source)
			require.Equal(t, []byte(callerLogin), creds.APIKey)
			if tc.enterprise {
				require.True(t, credentials.ClaudeEnterpriseOnly(claude.capturedCtx), "the served attempt must stay under enterprise-only billing")
			}
		})
	}
}

func TestAlternativeOfAnotherProviderIgnoresCallerHeaders(t *testing.T) {
	const callerChosenToken = "synthetic-caller-chosen-token"
	claude := &bypassFakeProvider{proxyErr: &providers.UpstreamErrorResponse{Status: http.StatusServiceUnavailable}}
	codex := &bypassFakeProvider{respBody: "codex answer"}
	leaser := &scriptedSubscriptionLeaser{leases: []subscriptions.Lease{{AccountID: "synthetic-codex-seat", AccessToken: "synthetic-codex-seat"}}}
	svc := newServiceWithProviders(t, map[string]providers.Client{providers.ProviderAnthropic: claude, providers.ProviderOpenAI: codex}).WithManagedSubscriptions(leaser)
	byok := &auth.ExternalAPIKey{Provider: providers.ProviderAnthropic, FundingPriority: auth.FundingPriorityPlanFirst, Plaintext: []byte("synthetic-byok")}
	ctx := context.WithValue(context.Background(), credentials.ExternalAPIKeysContextKey{}, []*auth.ExternalAPIKey{byok})
	ctx = credentials.WithManagedSubscriptionCandidates(ctx, []*auth.SubscriptionAccount{{ID: "synthetic-codex-seat", Provider: auth.SubscriptionProviderCodex, Enabled: true, State: auth.SubscriptionAccountStateUnknown}})
	ctx = flags.WithOverrides(ctx, flags.Overrides{Bools: map[flags.Key]bool{flags.KeyOwnSeatFirst: true}})
	headers := http.Header{}
	headers.Set("x-api-key", "sk-ant-api03-synthetic-caller-key")
	headers.Set("Authorization", "Bearer "+callerChosenToken)
	headers.Set(requestcontext.ChatGPTAccountIDHeader, "synthetic-caller-chosen-account")
	model := catalog.ModelIDClaudeOpus48.String()
	ctx = svc.resolveCredentials(ctx, providers.ProviderAnthropic, model, headers)

	recorder := httptest.NewRecorder()
	buffer := newPreludeBuffer(recorder)
	in := plannedInputs(t.Context(), recorder, buffer, []catalog.ProviderBinding{{Provider: providers.ProviderAnthropic}}, nil)
	in.InitialDecision = router.Decision{Provider: providers.ProviderAnthropic, Model: model}
	in.SubscriptionStateHeaders = headers
	in.Alternatives = []router.Decision{{Provider: providers.ProviderOpenAI, Model: codexCoveredModel}}
	in.BuildAlternative = func(router.Decision) (dispatch.UpstreamAttempt, error) { return in.Attempt, nil }
	_, _ = fallbackFor(svc).Dispatch(ctx, in)

	require.Equal(t, 1, codex.dispatches, "the Codex alternative must be attempted after the Claude target fails")
	creds := credentials.CredentialsFromContext(codex.capturedCtx)
	require.NotNil(t, creds)
	require.NotEqual(t, []byte(callerChosenToken), creds.APIKey, "an inbound header must not fund an alternative on another provider")
}
