package proxy

import (
	"context"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"weave-os/router/internal/auth"
	"weave-os/router/internal/credentials"
	"weave-os/router/internal/dispatch"
	"weave-os/router/internal/providers"
	"weave-os/router/internal/providers/anthropic"
	"weave-os/router/internal/providers/openai"
	"weave-os/router/internal/providers/openaicompat"
	"weave-os/router/internal/requestcontext"
	"weave-os/router/internal/router/candidates"
	"weave-os/router/internal/subscriptions"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/tidwall/gjson"
)

const syntheticNativeResponsesStream = "data: {\"type\":\"response.created\",\"sequence_number\":0,\"response\":{\"id\":\"resp_synthetic\",\"status\":\"in_progress\",\"output\":[]}}\n\n" +
	"data: {\"type\":\"response.output_item.added\",\"sequence_number\":1,\"output_index\":0,\"item\":{\"id\":\"msg_synthetic\",\"type\":\"message\",\"role\":\"assistant\",\"status\":\"in_progress\",\"content\":[]}}\n\n" +
	"data: {\"type\":\"response.output_text.delta\",\"sequence_number\":2,\"item_id\":\"msg_synthetic\",\"output_index\":0,\"content_index\":0,\"delta\":\"synthetic answer\"}\n\n" +
	"data: {\"type\":\"response.output_item.done\",\"sequence_number\":3,\"output_index\":0,\"item\":{\"id\":\"msg_synthetic\",\"type\":\"message\",\"role\":\"assistant\",\"status\":\"completed\",\"content\":[{\"type\":\"output_text\",\"text\":\"synthetic answer\"}]}}\n\n" +
	"data: {\"type\":\"response.completed\",\"sequence_number\":4,\"response\":{\"id\":\"resp_synthetic\",\"status\":\"completed\",\"output\":[{\"id\":\"msg_synthetic\",\"type\":\"message\",\"role\":\"assistant\",\"status\":\"completed\",\"content\":[{\"type\":\"output_text\",\"text\":\"synthetic answer\"}]}],\"usage\":{\"input_tokens\":11,\"output_tokens\":7}}}\n\n"

func newResponsesSubscriptionMarkerTestService(t *testing.T) (*Service, *[]string) {
	t.Helper()
	var models []string
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if serveSyntheticCodexQuota(w, r) {
			return
		}
		body, _ := io.ReadAll(r.Body)
		models = append(models, gjson.GetBytes(body, "model").String())
		w.Header().Set("Content-Type", "text/event-stream")
		_, _ = io.WriteString(w, syntheticNativeResponsesStream)
	}))
	t.Cleanup(upstream.Close)
	codexClient := openai.NewClient("expensive-paid-key", upstream.URL)
	codexClient.SetCodexBaseURL(upstream.URL)
	svc := withHMMPorts(NewService(stateModelRouter{}, dispatch.NewClients(map[string]providers.Client{
		providers.ProviderAnthropic:  anthropic.NewClient("expensive-paid-key", upstream.URL),
		providers.ProviderOpenAI:     codexClient,
		providers.ProviderOpenRouter: openaicompat.NewClient("cheap-paid-key", upstream.URL),
	}), nil, nil, false, "", "", nil)).
		WithManagedSubscriptions(&stateModelLeaser{activeProviders: map[subscriptions.Provider]bool{subscriptions.ProviderCodex: true}}).
		WithDeploymentKeyedProviders(candidates.ModelSet([]string{providers.ProviderAnthropic, providers.ProviderOpenAI, providers.ProviderOpenRouter}))
	return svc, &models
}

func responsesSubscriptionMarkerTestContext(clientApp string) context.Context {
	ctx := context.WithValue(managedSubscriptionTestContext(), credentials.ManagedSubscriptionProvidersContextKey{}, map[auth.SubscriptionProvider]struct{}{auth.SubscriptionProviderClaude: {}, auth.SubscriptionProviderCodex: {}})
	ctx = context.WithValue(ctx, requestcontext.InstallationSubscriptionModelsWhenActiveContextKey{}, []string{stateClaudeModel, stateCodexModel})
	ctx = context.WithValue(ctx, requestcontext.InstallationSubscriptionModelsWhenInactiveContextKey{}, []string{statePaidModel})
	ctx = context.WithValue(ctx, credentials.OpenAISubscriptionContextKey{}, codexTestToken)
	ctx = context.WithValue(ctx, credentials.OpenAIAccountIDContextKey{}, codexTestAccountID)
	ctx = context.WithValue(ctx, ClientIdentityContextKey{}, ClientIdentity{ClientApp: clientApp})
	return ctx
}

// When subscription-state dispatch reroutes a cross-family Responses pick to
// the same Codex-included model that already served the prior turn, a client
// without eager Responses terminal surfaces must not receive the unserved
// primary model's routing marker.
func TestResponsesSubscriptionRerouteSuppressesStalePrimaryMarker(t *testing.T) {
	body := fmt.Sprintf(`{"model":"auto","stream":true,"input":[`+
		`{"type":"message","role":"user","content":[{"type":"input_text","text":"initial prompt"}]},`+
		`{"type":"message","role":"assistant","content":[{"type":"output_text","text":"\u2063\u2060\u2063\u2060✦ **Weave Router** → %s · best pick for this turn\n\nprior answer"}]},`+
		`{"type":"message","role":"user","content":[{"type":"input_text","text":"synthetic continuation"}]}`+
		`],"tools":[{"type":"function","name":"exec","parameters":{"type":"object","properties":{}}}]}`, stateCodexModel)
	svc, models := newResponsesSubscriptionMarkerTestService(t)
	ctx := responsesSubscriptionMarkerTestContext(requestcontext.ClientAppDevinDesktop)

	rec := httptest.NewRecorder()
	req := httptest.NewRequestWithContext(t.Context(), http.MethodPost, requestcontext.RoutePathResponses, strings.NewReader(body))
	req.Header.Set("X-Routing-Marker", "true")
	err := svc.ProxyOpenAIResponses(ctx, []byte(body), rec, req)

	require.NoError(t, err)
	require.Equal(t, []string{stateCodexModel}, *models)
	out := rec.Body.String()
	assert.Contains(t, out, "synthetic answer")
	assert.Contains(t, out, `"type":"response.completed"`)
	assert.NotContains(t, out, stateClaudeModel, "stale unserved primary model must not be announced")
	assert.NotContains(t, out, "Weave credits", "stale paid funding source must not be announced")
	assert.NotContains(t, out, "Weave Router", "same-model subscription continuation must not emit a banner")
}

// When subscription-state dispatch reroutes a cross-family Responses pick on a
// fresh turn (no prior served model), the stream must announce the served
// subscription model and never the unserved primary model.
func TestResponsesSubscriptionRerouteEmitsActualTargetMarker(t *testing.T) {
	svc, models := newResponsesSubscriptionMarkerTestService(t)
	ctx := responsesSubscriptionMarkerTestContext(requestcontext.ClientAppDevinDesktop)

	body := `{"model":"auto","stream":true,"input":[{"type":"message","role":"user","content":[{"type":"input_text","text":"synthetic first turn"}]}],"tools":[{"type":"function","name":"exec","parameters":{"type":"object","properties":{}}}]}`
	rec := httptest.NewRecorder()
	req := httptest.NewRequestWithContext(t.Context(), http.MethodPost, requestcontext.RoutePathResponses, strings.NewReader(body))
	req.Header.Set("X-Routing-Marker", "true")
	err := svc.ProxyOpenAIResponses(ctx, []byte(body), rec, req)

	require.NoError(t, err)
	require.Equal(t, []string{stateCodexModel}, *models)
	out := rec.Body.String()
	assert.Contains(t, out, "synthetic answer")
	assert.Contains(t, out, `"type":"response.completed"`)
	assert.NotContains(t, out, "→ "+stateClaudeModel, "unserved primary model must not be announced")
	assert.NotContains(t, out, "Weave credits", "unserved paid funding must not be announced")
	assert.Contains(t, out, "→ "+stateCodexModel, "actual served subscription model must be announced")
}

type twoAccountCodexLeaser struct {
	scriptedSubscriptionLeaser
	accounts []string
}

func (l *twoAccountCodexLeaser) Lease(_ context.Context, owner auth.SubscriptionOwner, provider subscriptions.Provider, _ string) (subscriptions.Lease, bool, error) {
	if provider != subscriptions.ProviderCodex {
		return subscriptions.Lease{}, true, subscriptions.ErrNoAvailableAccount
	}
	for _, account := range l.accounts {
		excluded := false
		for _, ex := range owner.ExcludedAccountIDs {
			if ex == account {
				excluded = true
				break
			}
		}
		if !excluded {
			return subscriptions.Lease{AccountID: account, AccessToken: "token-" + account, ProviderAccount: "workspace-" + account, OwnerID: "synthetic-owner"}, true, nil
		}
	}
	return subscriptions.Lease{}, true, subscriptions.ErrNoAvailableAccount
}

// When a non-eager Responses subscription attempt fails on the first leased
// account and retries a second account, discarding the uncommitted prelude must
// reset the notice writer so the retry emits response.created.
func TestResponsesSubscriptionAccountRetryPreservesResponseCreated(t *testing.T) {
	var attempts int
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if serveSyntheticCodexQuota(w, r) {
			return
		}
		attempts++
		if attempts == 1 {
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(http.StatusBadGateway)
			_, _ = io.WriteString(w, `{"error":{"message":"synthetic seat failure"}}`)
			return
		}
		w.Header().Set("Content-Type", "text/event-stream")
		_, _ = io.WriteString(w, syntheticNativeResponsesStream)
	}))
	t.Cleanup(upstream.Close)
	codexClient := openai.NewClient("expensive-paid-key", upstream.URL)
	codexClient.SetCodexBaseURL(upstream.URL)
	svc := withHMMPorts(NewService(stateModelRouter{}, dispatch.NewClients(map[string]providers.Client{
		providers.ProviderAnthropic:  anthropic.NewClient("expensive-paid-key", upstream.URL),
		providers.ProviderOpenAI:     codexClient,
		providers.ProviderOpenRouter: openaicompat.NewClient("cheap-paid-key", upstream.URL),
	}), nil, nil, false, "", "", nil)).
		WithManagedSubscriptions(&twoAccountCodexLeaser{accounts: []string{"synthetic-codex-1", "synthetic-codex-2"}}).
		WithDeploymentKeyedProviders(candidates.ModelSet([]string{providers.ProviderAnthropic, providers.ProviderOpenAI, providers.ProviderOpenRouter}))

	ctx := responsesSubscriptionMarkerTestContext(requestcontext.ClientAppDevinDesktop)
	body := `{"model":"auto","stream":true,"input":[{"type":"message","role":"user","content":[{"type":"input_text","text":"synthetic retry turn"}]}],"tools":[{"type":"function","name":"exec","parameters":{"type":"object","properties":{}}}]}`
	rec := httptest.NewRecorder()
	req := httptest.NewRequestWithContext(t.Context(), http.MethodPost, requestcontext.RoutePathResponses, strings.NewReader(body))
	req.Header.Set("X-Routing-Marker", "true")

	err := svc.ProxyOpenAIResponses(ctx, []byte(body), rec, req)
	require.NoError(t, err)
	require.Equal(t, 2, attempts, "expected retry on second subscription account")
	out := rec.Body.String()
	assert.Contains(t, out, `"type":"response.created"`, "retried stream must include response.created")
	assert.Contains(t, out, `"type":"response.completed"`)
	assert.Contains(t, out, "synthetic answer")
}
