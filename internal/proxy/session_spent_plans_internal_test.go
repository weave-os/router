package proxy

import (
	"context"
	"net/http"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"weave-os/router/internal/auth"
	"weave-os/router/internal/credentials"
	"weave-os/router/internal/dispatch"
	"weave-os/router/internal/flags"
	"weave-os/router/internal/providers"
	"weave-os/router/internal/router"
)

func TestCallerLoginKeepsItsPlanWhenLinkedSeatsAreSpent(t *testing.T) {
	svc := wireCredentialPorts(&Service{engine: dispatch.NewEngine(nil), strategyServing: hmmPorts(), clock: time.Now})
	reset := svc.clock.Now().Add(time.Hour)
	turn := func() context.Context {
		ctx := flags.WithOverrides(credentials.WithManagedSubscriptionUsage(context.Background()), flags.Overrides{Bools: map[flags.Key]bool{flags.KeyClaudeEnterpriseOnly: false}})
		ctx = credentials.WithManagedSubscriptionCandidates(ctx, []*auth.SubscriptionAccount{
			{ID: "claude-seat", Provider: auth.SubscriptionProviderClaude, Enabled: true, State: auth.SubscriptionAccountStateExhausted, CooldownUntil: &reset},
		})
		return context.WithValue(ctx, ClientIdentityContextKey{}, ClientIdentity{SessionID: "caller-login-session"})
	}
	models := []string{stateClaudeModel, stateCodexModel}

	callerLogin := http.Header{"Authorization": {"Bearer sk-ant-oat01-caller"}}
	attempt, _ := sessionAttemptModels(turn(), svc, callerLogin, models, false, admitsAll)
	require.Equal(t, models, attempt, "the caller's own Claude login can still serve")

	attempt, _ = sessionAttemptModels(turn(), svc, http.Header{}, models, false, admitsAll)
	require.Equal(t, []string{stateCodexModel}, attempt, "without a caller login the spent linked plan is left")
}

func TestCodexExtraCreditsDoNotKeepARecordedSpentPlan(t *testing.T) {
	svc := wireCredentialPorts(&Service{engine: dispatch.NewEngine(nil), strategyServing: hmmPorts(), clock: time.Now})
	svc.credentials.CodexExtraCredits = true
	reset := svc.clock.Now().Add(time.Hour)
	ctx := credentials.WithManagedSubscriptionCandidates(credentials.WithManagedSubscriptionUsage(context.Background()), []*auth.SubscriptionAccount{
		{ID: "codex-seat", Provider: auth.SubscriptionProviderCodex, Enabled: true, State: auth.SubscriptionAccountStateExhausted, CooldownUntil: &reset},
	})
	ctx = context.WithValue(ctx, ClientIdentityContextKey{}, ClientIdentity{SessionID: "codex-extra-credits-session"})

	attempt, _ := sessionAttemptModels(ctx, svc, http.Header{}, []string{stateClaudeModel, stateCodexModel}, false, admitsAll)
	require.Equal(t, []string{stateClaudeModel}, attempt, "admission refuses a seat with recorded quota exhaustion even with extra credits, so the plan is left")
}

func TestSpentCallerClaudeLoginIsLeftForTheSession(t *testing.T) {
	svc := wireCredentialPorts(&Service{engine: dispatch.NewEngine(nil), strategyServing: hmmPorts(), clock: time.Now})
	ctx := flags.WithOverrides(credentials.WithManagedSubscriptionUsage(context.Background()), flags.Overrides{Bools: map[flags.Key]bool{flags.KeyClaudeEnterpriseOnly: false}})
	ctx = context.WithValue(ctx, ClientIdentityContextKey{}, ClientIdentity{SessionID: "spent-caller-login-session"})
	callerLogin := http.Header{"Authorization": {"Bearer sk-ant-oat01-caller"}}
	spent := &providers.UpstreamErrorResponse{Status: http.StatusTooManyRequests, Headers: http.Header{
		"Anthropic-Ratelimit-Unified-5h-Utilization": {"1.0"},
		"Anthropic-Ratelimit-Unified-5h-Reset":       {svc.clock.Now().Add(time.Hour).UTC().Format(time.RFC3339)},
	}}

	leaveFailedSubscriptionTarget(ctx, svc, callerLogin, router.Decision{Provider: providers.ProviderAnthropic, Model: stateClaudeModel}, spent)

	attempt, _ := sessionAttemptModels(ctx, svc, callerLogin, []string{stateClaudeModel, stateCodexModel}, false, admitsAll)
	require.Equal(t, []string{stateCodexModel}, attempt, "a caller Claude login that reported its quota spent is not retried")
}

func TestSpentCallerClaudeLoginReturnsAfterItsOwnReset(t *testing.T) {
	now := time.Date(2026, 12, 7, 20, 0, 0, 0, time.UTC)
	svc := wireCredentialPorts(&Service{engine: dispatch.NewEngine(nil), strategyServing: hmmPorts(), clock: func() time.Time { return now }})
	ctx := flags.WithOverrides(credentials.WithManagedSubscriptionUsage(context.Background()), flags.Overrides{Bools: map[flags.Key]bool{flags.KeyClaudeEnterpriseOnly: false}})
	ctx = context.WithValue(ctx, ClientIdentityContextKey{}, ClientIdentity{SessionID: "caller-login-reset-session"})
	callerLogin := http.Header{"Authorization": {"Bearer sk-ant-oat01-caller"}}
	reset := now.Add(time.Hour)
	spent := &providers.UpstreamErrorResponse{Status: http.StatusTooManyRequests, Headers: http.Header{
		"Anthropic-Ratelimit-Unified-5h-Utilization": {"1.0"},
		"Anthropic-Ratelimit-Unified-5h-Reset":       {reset.UTC().Format(time.RFC3339)},
	}}
	leaveFailedSubscriptionTarget(ctx, svc, callerLogin, router.Decision{Provider: providers.ProviderAnthropic, Model: stateClaudeModel}, spent)

	attempt, _ := sessionAttemptModels(ctx, svc, callerLogin, []string{stateClaudeModel}, false, admitsAll)
	require.Empty(t, attempt, "the spent login stays left before its reset")

	now = reset.Add(time.Minute)
	attempt, _ = sessionAttemptModels(ctx, svc, callerLogin, []string{stateClaudeModel, stateCodexModel}, false, admitsAll)
	require.Equal(t, []string{stateCodexModel}, attempt, "a reset login stays left while another plan can serve")

	attempt, _ = sessionAttemptModels(ctx, svc, callerLogin, []string{stateClaudeModel}, false, admitsAll)
	require.Equal(t, []string{stateClaudeModel}, attempt, "a reset login returns when it is the only subscription left")

	spentAgain := &providers.UpstreamErrorResponse{Status: http.StatusTooManyRequests, Headers: http.Header{
		"Anthropic-Ratelimit-Unified-5h-Utilization": {"1.0"},
		"Anthropic-Ratelimit-Unified-5h-Reset":       {now.Add(5 * time.Hour).UTC().Format(time.RFC3339)},
	}}
	leaveFailedSubscriptionTarget(ctx, svc, callerLogin, router.Decision{Provider: providers.ProviderAnthropic, Model: stateClaudeModel}, spentAgain)
	attempt, _ = sessionAttemptModels(ctx, svc, callerLogin, []string{stateClaudeModel}, false, admitsAll)
	require.Empty(t, attempt, "a returned login that spends its quota again is left until its new reset")
}

func TestOnlyRemainingPlanReturnsOnceItsSeatsReset(t *testing.T) {
	now := time.Date(2026, 12, 7, 20, 0, 0, 0, time.UTC)
	svc := wireCredentialPorts(&Service{engine: dispatch.NewEngine(nil), strategyServing: hmmPorts(), clock: func() time.Time { return now }})
	reset := now.Add(time.Hour)
	turn := func(seats ...*auth.SubscriptionAccount) context.Context {
		ctx := flags.WithOverrides(credentials.WithManagedSubscriptionUsage(context.Background()), flags.Overrides{Bools: map[flags.Key]bool{flags.KeyClaudeEnterpriseOnly: false}})
		ctx = credentials.WithManagedSubscriptionCandidates(ctx, seats)
		return context.WithValue(ctx, ClientIdentityContextKey{}, ClientIdentity{SessionID: "reset-plan-session"})
	}
	claudeSeat := &auth.SubscriptionAccount{ID: "claude-seat", Provider: auth.SubscriptionProviderClaude, Enabled: true, State: auth.SubscriptionAccountStateExhausted, CooldownUntil: &reset}
	codexSeat := &auth.SubscriptionAccount{ID: "codex-seat", Provider: auth.SubscriptionProviderCodex, Enabled: true, State: auth.SubscriptionAccountStateActive}
	both := []string{stateClaudeModel, stateCodexModel}

	attempt, _ := sessionAttemptModels(turn(claudeSeat, codexSeat), svc, http.Header{}, both, false, admitsAll)
	require.Equal(t, []string{stateCodexModel}, attempt, "the spent Claude plan is left")

	now = reset.Add(time.Minute)
	attempt, _ = sessionAttemptModels(turn(claudeSeat, codexSeat), svc, http.Header{}, both, false, admitsAll)
	require.Equal(t, []string{stateCodexModel}, attempt, "a reset plan stays left while another plan can serve")

	attempt, _ = sessionAttemptModels(turn(claudeSeat), svc, http.Header{}, []string{stateClaudeModel}, false, admitsAll)
	require.Equal(t, []string{stateClaudeModel}, attempt, "a reset plan returns when it is the only subscription left")
}

func admitsAll(string) bool { return true }

func TestResetPlanReturnsWhenTheRequestExcludesEveryOtherPlan(t *testing.T) {
	now := time.Date(2026, 12, 7, 20, 0, 0, 0, time.UTC)
	svc := wireCredentialPorts(&Service{engine: dispatch.NewEngine(nil), strategyServing: hmmPorts(), clock: func() time.Time { return now }})
	reset := now.Add(time.Hour)
	turn := func(seats ...*auth.SubscriptionAccount) context.Context {
		ctx := flags.WithOverrides(credentials.WithManagedSubscriptionUsage(context.Background()), flags.Overrides{Bools: map[flags.Key]bool{flags.KeyClaudeEnterpriseOnly: false}})
		ctx = credentials.WithManagedSubscriptionCandidates(ctx, seats)
		return context.WithValue(ctx, ClientIdentityContextKey{}, ClientIdentity{SessionID: "excluded-alternative-session"})
	}
	claudeSeat := &auth.SubscriptionAccount{ID: "claude-seat", Provider: auth.SubscriptionProviderClaude, Enabled: true, State: auth.SubscriptionAccountStateExhausted, CooldownUntil: &reset}
	codexSeat := &auth.SubscriptionAccount{ID: "codex-seat", Provider: auth.SubscriptionProviderCodex, Enabled: true, State: auth.SubscriptionAccountStateActive}
	both := []string{stateClaudeModel, stateCodexModel}
	attempt, _ := sessionAttemptModels(turn(claudeSeat, codexSeat), svc, http.Header{}, both, false, admitsAll)
	require.Equal(t, []string{stateCodexModel}, attempt, "the spent Claude plan is excluded before its reset")

	now = reset.Add(time.Minute)
	claudeOnly := func(model string) bool { return model == stateClaudeModel }
	_, lastResort := sessionAttemptModels(turn(claudeSeat, codexSeat), svc, http.Header{}, both, false, claudeOnly)
	require.Contains(t, lastResort, stateClaudeModel, "a reset plan returns when the request rules out every other plan's models")
}

func TestSpentCodexLoginWithUnknownResetReturnsWhenItIsTheOnlySubscriptionLeft(t *testing.T) {
	svc := wireCredentialPorts(&Service{engine: dispatch.NewEngine(nil), strategyServing: hmmPorts(), clock: time.Now})
	ctx := context.WithValue(codexSubscriptionTestCtx(), ClientIdentityContextKey{}, ClientIdentity{SessionID: "unknown-reset-codex-login-session"})
	spent := &providers.UpstreamErrorResponse{Status: http.StatusTooManyRequests, Body: []byte(`{"error":{"type":"insufficient_quota"}}`)}
	leaveFailedSubscriptionTarget(ctx, svc, http.Header{}, router.Decision{Provider: providers.ProviderOpenAI, Model: stateCodexModel}, spent)

	attempt, _ := sessionAttemptModels(ctx, svc, http.Header{}, []string{stateClaudeModel, stateCodexModel}, false, admitsAll)
	require.Equal(t, []string{stateClaudeModel}, attempt, "a spent login with no known reset is left while another plan can serve")

	attempt, _ = sessionAttemptModels(ctx, svc, http.Header{}, []string{stateCodexModel}, false, admitsAll)
	require.Equal(t, []string{stateCodexModel}, attempt, "a spent login with no known reset is retried rather than refusing the turn")
}

func TestSpentPlanKeepsAResetReportedAfterItWasRecordedWithoutOne(t *testing.T) {
	now := time.Date(2026, 12, 7, 20, 0, 0, 0, time.UTC)
	svc := wireCredentialPorts(&Service{engine: dispatch.NewEngine(nil), strategyServing: hmmPorts(), clock: func() time.Time { return now }})
	ctx := context.WithValue(codexSubscriptionTestCtx(), ClientIdentityContextKey{}, ClientIdentity{SessionID: "late-reset-codex-login-session"})
	codex := router.Decision{Provider: providers.ProviderOpenAI, Model: stateCodexModel}
	leaveFailedSubscriptionTarget(ctx, svc, http.Header{}, codex, &providers.UpstreamErrorResponse{Status: http.StatusTooManyRequests, Body: []byte(`{"error":{"type":"insufficient_quota"}}`)})
	leaveFailedSubscriptionTarget(ctx, svc, http.Header{}, codex, &providers.UpstreamErrorResponse{Status: http.StatusTooManyRequests, Body: []byte(`{"error":{"type":"usage_limit_reached","resets_in_seconds":3600}}`)})

	now = now.Add(time.Minute)
	attempt, _ := sessionAttemptModels(ctx, svc, http.Header{}, []string{stateCodexModel}, false, admitsAll)
	require.Empty(t, attempt, "the login stays left until the reset its later failure reported")

	now = now.Add(time.Hour)
	attempt, _ = sessionAttemptModels(ctx, svc, http.Header{}, []string{stateCodexModel}, false, admitsAll)
	require.Equal(t, []string{stateCodexModel}, attempt, "the login returns once that reset passes")
}

func TestSpentPlanKeepsTheLaterOfTwoReportedResets(t *testing.T) {
	now := time.Date(2026, 12, 7, 20, 0, 0, 0, time.UTC)
	svc := wireCredentialPorts(&Service{engine: dispatch.NewEngine(nil), strategyServing: hmmPorts(), clock: func() time.Time { return now }})
	ctx := context.WithValue(codexSubscriptionTestCtx(), ClientIdentityContextKey{}, ClientIdentity{SessionID: "longer-reset-codex-login-session"})
	codex := router.Decision{Provider: providers.ProviderOpenAI, Model: stateCodexModel}
	leaveFailedSubscriptionTarget(ctx, svc, http.Header{}, codex, &providers.UpstreamErrorResponse{Status: http.StatusTooManyRequests, Body: []byte(`{"error":{"type":"usage_limit_reached","resets_in_seconds":3600}}`)})
	leaveFailedSubscriptionTarget(ctx, svc, http.Header{}, codex, &providers.UpstreamErrorResponse{Status: http.StatusTooManyRequests, Body: []byte(`{"error":{"type":"usage_limit_reached","resets_in_seconds":7200}}`)})

	now = now.Add(90 * time.Minute)
	attempt, _ := sessionAttemptModels(ctx, svc, http.Header{}, []string{stateCodexModel}, false, admitsAll)
	require.Empty(t, attempt, "the login stays left until the later reported reset")
}
