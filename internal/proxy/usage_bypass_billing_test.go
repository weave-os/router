package proxy_test

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"weave-os/router/internal/billing"
	"weave-os/router/internal/credentials"
	"weave-os/router/internal/credentials/usage"
	"weave-os/router/internal/dispatch"
	"weave-os/router/internal/providers"
	"weave-os/router/internal/proxy"
	"weave-os/router/internal/requestcontext"
	"weave-os/router/internal/router"
	"weave-os/router/internal/router/hmm"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

type planFaultProvider struct {
	*fakeProvider
	planErr   error
	planCalls int
}

func (p *planFaultProvider) Proxy(ctx context.Context, decision router.Decision, prep providers.PreparedRequest, w http.ResponseWriter, r *http.Request) error {
	if creds := credentials.CredentialsFromContext(ctx); p.planErr != nil && creds != nil && creds.OAuth {
		p.planCalls++
		return p.planErr
	}
	return p.fakeProvider.Proxy(ctx, decision, prep, w, r)
}

func serveCodexBypassChatTurn(t *testing.T, planErr error) (*planFaultProvider, []billing.DebitParams) {
	t.Helper()
	repo := &capturingBillingRepo{}
	fr := &fakeRouter{decision: router.Decision{Provider: providers.ProviderOpenAI, Model: "gpt-5.6-terra"}}
	upstream := &planFaultProvider{fakeProvider: &fakeProvider{proxyResponse: responsesTextUpstream}, planErr: planErr}
	obs := usage.NewObserver([]byte("salt"), 10*time.Minute, time.Now)
	obs.Record(obs.Key([]byte(laneAdmissionCodexToken)), usage.Snapshot{
		Primary: usage.Window{UsedPercent: 0.20, WindowMinutes: 300},
	})
	svc := proxy.WithDeps(proxy.WithStrategyPorts(proxy.NewService(fr, dispatch.NewClients(map[string]providers.Client{providers.ProviderOpenAI: upstream}), nil, nil, false, providers.ProviderOpenAI, "gpt-5.6-terra", nil), hmm.ServingPorts()), proxy.Deps{Telemetry: proxy.TelemetryDeps{Billing: billing.NewService(repo)}}).
		WithUsageObserver(obs).
		WithDeploymentKeyedProviders(map[string]struct{}{providers.ProviderOpenAI: {}}).
		WithRetrySleep(noRetrySleep)

	threshold := 0.80
	ctx := context.WithValue(context.Background(), requestcontext.ExternalIDContextKey{}, "org-usage-bypass")
	ctx = context.WithValue(ctx, credentials.OpenAISubscriptionContextKey{}, laneAdmissionCodexToken)
	ctx = context.WithValue(ctx, credentials.OpenAIAccountIDContextKey{}, "account-1")
	ctx = context.WithValue(ctx, requestcontext.InstallationUsageBypassContextKey{}, requestcontext.UsageBypassConfig{Enabled: true, Threshold: &threshold})
	body := []byte(`{"model":"gpt-5.6-sol","messages":[{"role":"user","content":"hi"}]}`)
	rec := httptest.NewRecorder()
	req := httptest.NewRequestWithContext(t.Context(), http.MethodPost, "/v1/chat/completions", strings.NewReader(""))

	require.NoError(t, svc.ProxyOpenAIChatCompletion(ctx, body, rec, req))
	require.Zero(t, fr.routeCalls, "the turn must take the usage-bypass lane, not the scorer")
	require.NotEmpty(t, upstream.proxyCreds, "one dispatch must serve the turn")
	return upstream, repo.recordedDebits()
}

func TestUsageBypass_CodexPlanOutage_ServedOnDeploymentKey_DebitsCost(t *testing.T) {
	planOutage := &providers.UpstreamErrorResponse{
		Status: http.StatusServiceUnavailable,
		Body:   []byte(`{"error":{"type":"server_error","message":"synthetic outage"}}`),
	}

	upstream, debits := serveCodexBypassChatTurn(t, planOutage)

	require.Positive(t, upstream.planCalls, "the bypass turn must first be attempted on the caller's Codex plan")
	served := upstream.proxyCreds[len(upstream.proxyCreds)-1]
	require.True(t, served == nil || !served.OAuth, "the retry must serve on the deployment OpenAI key")
	require.Len(t, debits, 1, "a served turn must debit exactly once")
	assert.Positive(t, debits[0].NotionalCostMicros)
	assert.Equal(t, -debits[0].NotionalCostMicros, debits[0].DeltaUsdMicros,
		"a usage-bypass turn served on the deployment key must debit its cost")
}

func TestUsageBypass_CodexServedOnSubscription_DebitsNothing(t *testing.T) {
	upstream, debits := serveCodexBypassChatTurn(t, nil)

	served := upstream.proxyCreds[len(upstream.proxyCreds)-1]
	require.NotNil(t, served, "the dispatch must carry the caller's subscription credential")
	require.True(t, served.OAuth, "the turn must serve on the caller's own Codex plan")
	require.Len(t, debits, 1, "a served turn must write exactly one ledger row")
	assert.Positive(t, debits[0].NotionalCostMicros)
	assert.Zero(t, debits[0].DeltaUsdMicros, "a usage-bypass turn served on the subscription must debit nothing")
}
