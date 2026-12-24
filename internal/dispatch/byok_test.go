package dispatch_test

import (
	"context"
	"net/http"
	"testing"

	"github.com/stretchr/testify/require"
	"weave-os/router/internal/auth"
	"weave-os/router/internal/credentials"
	"weave-os/router/internal/dispatch"
	"weave-os/router/internal/inference"
	"weave-os/router/internal/providers"
	"weave-os/router/internal/requestcontext"
)

func TestBYOKGatewayRateLimit(t *testing.T) {
	key := &auth.ExternalAPIKey{ID: "external", Provider: primary.Provider, BaseURL: "https://gateway.example", AuthType: auth.AuthTypeBearer, Plaintext: []byte("synthetic-primary-key\nsynthetic-secondary-key")}
	creds := credentials.BuildCredentialsMap([]*auth.ExternalAPIKey{key})[primary.Provider]
	ctx := requestcontext.WithCredentials(t.Context(), creds)
	executor := newExecutor(t, map[string]providers.Client{primary.Provider: &fakeUpstream{}, backup.Provider: &fakeUpstream{}}, &recorder{})
	var seen []string
	_, err := executor.Run(ctx, inference.InvocationRequest{}, fakePlan{selected: primary, alternatives: []inference.Target{backup}}, dispatch.Transport{
		Attempt: func(ctx context.Context, a dispatch.Attempt, _ providers.Client) error {
			if a.Target.Provider != primary.Provider {
				seen = append(seen, "other provider")
				return nil
			}
			c := requestcontext.CredentialsFromContext(ctx)
			require.Equal(t, key.BaseURL, c.BaseURL)
			switch string(c.APIKey) {
			case "synthetic-primary-key":
				seen = append(seen, "primary")
			case "synthetic-secondary-key":
				seen = append(seen, "secondary")
				return nil
			default:
				seen = append(seen, "unsplit credential")
			}
			return &providers.UpstreamErrorResponse{Status: http.StatusTooManyRequests}
		},
	})
	require.NoError(t, err)
	require.Equal(t, []string{"primary", "secondary"}, seen)
}

func TestBYOKRotationBoundaries(t *testing.T) {
	for _, tc := range []struct {
		name                                     string
		statuses                                 []int
		want                                     []int
		committed, cancelMidAttempt, alternative bool
		limit                                    int
		thirdKey                                 bool
	}{
		{name: "exhausted", statuses: []int{429, 429}, want: []int{0, 1}},
		{name: "third key succeeds", statuses: []int{429, 429, 200}, thirdKey: true, want: []int{0, 1, 3}},
		{name: "fallback after exhaustion", statuses: []int{429, 429, 200}, alternative: true, want: []int{0, 1, 2}},
		{name: "budget includes rotation", statuses: []int{429, 429}, alternative: true, limit: 2, want: []int{0, 1}},
		{name: "commit", statuses: []int{429}, committed: true, want: []int{0}},
		{name: "cancel", statuses: []int{429}, cancelMidAttempt: true, want: []int{0}},
		{name: "unauthorized", statuses: []int{401}, want: []int{0}},
		{name: "transient failure on backup", statuses: []int{429, 503, 200}, want: []int{0, 1, 1}},
		{name: "transient failure on primary", statuses: []int{503, 200}, want: []int{0, 0}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			key := &auth.ExternalAPIKey{ID: "external", Provider: primary.Provider, AuthType: auth.AuthTypeBearer, Plaintext: []byte("synthetic-primary\nsynthetic-backup")}
			if tc.thirdKey {
				key.Plaintext = append(key.Plaintext, []byte("\nsynthetic-third")...)
			}
			creds := credentials.BuildCredentialsMap([]*auth.ExternalAPIKey{key})[primary.Provider]
			plan := fakePlan{selected: primary, budget: inference.BudgetSpec{MaxAttempts: tc.limit}}
			if tc.alternative {
				plan.alternatives = []inference.Target{backup}
			}
			executor := newExecutor(t, map[string]providers.Client{primary.Provider: &fakeUpstream{}, backup.Provider: &fakeUpstream{}}, &recorder{})
			var seen []int
			result, err := executor.Run(ctx, inference.InvocationRequest{}, plan, dispatch.Transport{
				Committed: func() bool { return tc.committed },
				Prepare: func(ctx context.Context, a dispatch.Attempt) (context.Context, error) {
					if a.Target.Provider == primary.Provider {
						return requestcontext.WithCredentials(ctx, creds), nil
					}
					return ctx, nil
				},
				Attempt: func(ctx context.Context, a dispatch.Attempt, _ providers.Client) error {
					c := requestcontext.CredentialsFromContext(ctx)
					switch {
					case a.Target.Provider == backup.Provider:
						require.Nil(t, c)
						seen = append(seen, 2)
					case string(c.APIKey) == "synthetic-primary":
						seen = append(seen, 0)
					case string(c.APIKey) == "synthetic-backup":
						require.NotEqual(t, creds.PrincipalID, c.PrincipalID)
						seen = append(seen, 1)
					case string(c.APIKey) == "synthetic-third":
						seen = append(seen, 3)
					default:
						t.Fatal("unknown credential")
					}
					if tc.cancelMidAttempt {
						cancel()
					}
					require.LessOrEqual(t, len(seen), len(tc.statuses))
					status := tc.statuses[len(seen)-1]
					if status == http.StatusOK {
						return nil
					}
					return &providers.UpstreamErrorResponse{Status: status}
				},
			})
			requireFinalOutcome(t, err, tc.cancelMidAttempt, tc.statuses[len(tc.statuses)-1])
			require.Equal(t, tc.want, seen)
			require.Equal(t, len(seen), result.Outcome.AttemptCount)
			require.Equal(t, "synthetic-primary", string(creds.APIKey))
		})
	}
}

func requireFinalOutcome(t *testing.T, err error, canceled bool, status int) {
	t.Helper()
	if canceled {
		require.ErrorIs(t, err, context.Canceled)
	} else if status == 200 {
		require.NoError(t, err)
	} else {
		var upstream *providers.UpstreamErrorResponse
		require.ErrorAs(t, err, &upstream)
		require.Equal(t, status, upstream.Status)
	}
}

func TestSubscriptionRateLimitDoesNotRotatePreparedPool(t *testing.T) {
	key := &auth.ExternalAPIKey{ID: "external", Provider: primary.Provider, AuthType: auth.AuthTypeBearer, Plaintext: []byte("synthetic-primary\nsynthetic-backup")}
	ctx := requestcontext.WithCredentials(t.Context(), credentials.BuildCredentialsMap([]*auth.ExternalAPIKey{key})[primary.Provider])
	executor := newExecutor(t, map[string]providers.Client{primary.Provider: &fakeUpstream{}, backup.Provider: &fakeUpstream{}}, &recorder{})
	var seen []string
	_, err := executor.Run(ctx, inference.InvocationRequest{}, fakePlan{selected: primary, alternatives: []inference.Target{backup}}, dispatch.Transport{
		FailedContext: func(ctx context.Context) context.Context {
			return requestcontext.WithCredentials(ctx, &requestcontext.Credentials{Source: requestcontext.SourceSubscription})
		},
		Attempt: func(_ context.Context, a dispatch.Attempt, _ providers.Client) error {
			seen = append(seen, a.Target.Provider)
			return &providers.UpstreamErrorResponse{Status: http.StatusTooManyRequests}
		},
	})
	requireFinalOutcome(t, err, false, http.StatusTooManyRequests)
	require.Equal(t, []string{primary.Provider, backup.Provider}, seen)
}
