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
	attempt, _ := sessionAttemptModels(turn(), svc, callerLogin, models, false)
	require.Equal(t, models, attempt, "the caller's own Claude login can still serve")

	attempt, _ = sessionAttemptModels(turn(), svc, http.Header{}, models, false)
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

	attempt, _ := sessionAttemptModels(ctx, svc, http.Header{}, []string{stateClaudeModel, stateCodexModel}, false)
	require.Equal(t, []string{stateClaudeModel}, attempt, "admission refuses a seat with recorded quota exhaustion even with extra credits, so the plan is left")
}
