package proxy

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"regexp"
	"strings"
	"testing"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/tidwall/gjson"

	"weave-os/router/internal/auth"
	"weave-os/router/internal/billing"
	"weave-os/router/internal/conversation"
	"weave-os/router/internal/credentials"
	"weave-os/router/internal/dispatch"
	"weave-os/router/internal/providers"
	"weave-os/router/internal/requestcontext"
	"weave-os/router/internal/router/candidates"
	"weave-os/router/internal/subscriptions/entitlement"
)

const listedForceable = "forceable"

var refusalCauseLine = regexp.MustCompile(`(?m)^- \d+ refused \(([^)]+)\): `)

func refusalCauseService(upstream *panicOnCallProvider, providerNames ...string) *Service {
	clients := make(map[string]providers.Client, len(providerNames))
	for _, name := range providerNames {
		clients[name] = upstream
	}
	return withHMMPorts(NewService(nil, dispatch.NewClients(clients), nil, newForceModelMapStore(), false,
		providers.ProviderAnthropic, "claude-haiku-4-5", nil)).
		WithDeploymentKeyedProviders(keyed(providerNames...))
}

func refusalCauseContext(clientApp string) context.Context {
	ctx := context.WithValue(context.Background(), requestcontext.InstallationIDContextKey{}, uuid.NewString())
	ctx = context.WithValue(ctx, requestcontext.APIKeyIDContextKey{}, "synthetic-key")
	return context.WithValue(ctx, ClientIdentityContextKey{}, ClientIdentity{ClientApp: clientApp, SessionID: "synthetic-session"})
}

func claudeCommandReply(t *testing.T, ctx context.Context, svc *Service, prompt string) string {
	t.Helper()
	body, err := json.Marshal(map[string]any{
		"model":      "claude-opus-4-8",
		"max_tokens": 100,
		"stream":     false,
		"messages":   []map[string]string{{"role": "user", "content": prompt}},
	})
	require.NoError(t, err)
	rec := httptest.NewRecorder()
	require.NoError(t, svc.ProxyMessages(ctx, body, rec, httptest.NewRequestWithContext(ctx, http.MethodPost, "/v1/messages", nil)))
	require.Equal(t, http.StatusOK, rec.Code)
	return gjson.Get(rec.Body.String(), "content.0.text").String()
}

// listedAs reads how the /list-models reply shows a model: forceable, the cause
// on its row label, or the only cause line when refused rows are unlabelled.
func listedAs(t *testing.T, reply, model string) string {
	t.Helper()
	for _, line := range strings.Split(reply, "\n") {
		if rest, ok := strings.CutPrefix(line, "  [x] "+model); ok && (rest == "" || rest[0] == ' ') {
			return listedForceable
		}
		rest, ok := strings.CutPrefix(line, "  [ ] "+model)
		if !ok || (rest != "" && rest[0] != ' ') {
			continue
		}
		if _, cause, labelled := strings.Cut(rest, " - "); labelled {
			return cause
		}
		causes := refusalCauseLine.FindAllStringSubmatch(reply, -1)
		require.Len(t, causes, 1, "an unlabelled refused row needs exactly one cause line")
		return causes[0][1]
	}
	require.Failf(t, "model not listed", "%s is missing from the reply", model)
	return ""
}

type listRefusalCase struct {
	providers []string
	decorate  func(context.Context) context.Context
	prepare   func(*Service)
	want      map[string]string
	footer    []string
	never     []string
}

func checkListRefusals(t *testing.T, cases map[string]listRefusalCase) {
	t.Helper()
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			upstream := &panicOnCallProvider{}
			svc := refusalCauseService(upstream, tc.providers...)
			if tc.prepare != nil {
				tc.prepare(svc)
			}
			ctx := refusalCauseContext(requestcontext.ClientAppClaudeCode)
			if tc.decorate != nil {
				ctx = tc.decorate(ctx)
			}

			reply := claudeCommandReply(t, ctx, svc, "/list-models")

			for model, want := range tc.want {
				assert.Equal(t, want, listedAs(t, reply, model), "how %s is listed", model)
			}
			for _, want := range tc.footer {
				assert.Contains(t, reply, want)
			}
			for _, unwanted := range tc.never {
				assert.NotContains(t, reply, unwanted)
			}
			assert.Zero(t, upstream.calls.Load())
		})
	}
}

func TestListModels_SaysWhyModelsAreRefused(t *testing.T) {
	withExcludedModels := func(models ...string) func(context.Context) context.Context {
		return func(ctx context.Context) context.Context {
			return context.WithValue(ctx, requestcontext.InstallationExcludedModelsContextKey{}, models)
		}
	}
	withExcludedProviders := func(names ...string) func(context.Context) context.Context {
		return func(ctx context.Context) context.Context {
			return context.WithValue(ctx, requestcontext.InstallationExcludedProvidersContextKey{}, names)
		}
	}
	checkListRefusals(t, map[string]listRefusalCase{
		"no policy, provider never configured": {
			providers: []string{providers.ProviderAnthropic},
			want:      map[string]string{"claude-opus-5-5": listedForceable, "gpt-5.6-sol": "no access"},
			never:     []string{"model or provider policy"},
		},
		"request allowlist header": {
			providers: []string{providers.ProviderAnthropic},
			decorate: func(ctx context.Context) context.Context {
				return ctxWithRequestSubset(ctx, "claude-opus-4-8")
			},
			want:   map[string]string{"claude-opus-4-8": listedForceable, "claude-opus-5-5": "request list"},
			footer: []string{"refused (request list): not in this request's x-weave-allowed-models header. Ask the client or gateway operator to review the list."},
		},
		"organization allowlist": {
			providers: []string{providers.ProviderAnthropic},
			decorate: func(ctx context.Context) context.Context {
				return context.WithValue(ctx, requestcontext.InstallationAllowedModelsContextKey{}, []string{"claude-opus-4-8"})
			},
			want: map[string]string{"claude-opus-4-8": listedForceable, "claude-opus-5-5": "org list"},
		},
		"plan boundary": {
			providers: []string{providers.ProviderAnthropic, providers.ProviderOpenRouter},
			decorate: func(ctx context.Context) context.Context {
				return entitlement.WithProductScope(ctx, entitlement.PlanMax)
			},
			want:   map[string]string{"claude-opus-5-5": "plan"},
			footer: []string{"refused (plan): not included in your plan."},
		},
		"request and organization checks precede the plan boundary": {
			providers: []string{providers.ProviderAnthropic, providers.ProviderOpenRouter},
			decorate: func(ctx context.Context) context.Context {
				ctx = entitlement.WithProductScope(ctx, entitlement.PlanMax)
				allowed := []string{"claude-opus-4-8", multiBindingModel}
				ctx = context.WithValue(ctx, requestcontext.InstallationAllowedModelsContextKey{}, allowed)
				requested := []string{"claude-opus-4-8", "claude-opus-5-5", multiBindingModel}
				return context.WithValue(ctx, requestcontext.RequestAllowedModelsContextKey{}, RequestAllowedModels{Requested: requested, Caller: requested, Effective: allowed})
			},
			want: map[string]string{"claude-opus-4-8": "plan", "claude-opus-5-5": "org list", "claude-haiku-4-5": "request list"},
		},
		"installation model exclusion": {
			providers: []string{providers.ProviderAnthropic},
			decorate:  withExcludedModels("claude-opus-5-5"),
			want:      map[string]string{"claude-opus-5-5": "excluded", "claude-opus-4-8": listedForceable},
		},
		"installation excludes the only provider serving a model": {
			providers: []string{providers.ProviderAnthropic},
			decorate:  withExcludedProviders(providers.ProviderAnthropic),
			want:      map[string]string{"claude-opus-5-5": "excluded"},
		},
		"installation excludes every provider serving a model": {
			providers: []string{providers.ProviderBedrock, providers.ProviderOpenRouter},
			decorate:  withExcludedProviders(providers.ProviderBedrock, providers.ProviderOpenRouter),
			want:      map[string]string{multiBindingModel: "excluded"},
		},
		"deployment override shadows the installation list": {
			providers: []string{providers.ProviderAnthropic},
			decorate:  withExcludedModels("claude-opus-5"),
			prepare:   func(svc *Service) { svc.WithExcludedModelsOverride([]string{"claude-opus-5-5"}) },
			want:      map[string]string{"claude-opus-5-5": "excluded", "claude-opus-5": listedForceable},
		},
	})
}

func TestListModels_FundingAndGateways(t *testing.T) {
	const gatewayURL = "https://gateway.example.com/v1"
	withKeys := func(ctx context.Context, keys ...*auth.ExternalAPIKey) context.Context {
		return context.WithValue(ctx, credentials.ExternalAPIKeysContextKey{}, keys)
	}
	withUnservingGateway := func(ctx context.Context) context.Context {
		return withKeys(ctx, gatewayKey(providers.ProviderOpenAIGateway, gatewayURL, "grok-4.6", "claude-haiku-4-5"))
	}
	rememberUnserved := func(svc *Service) {
		svc.engine.RememberGatewayLacksModel(gatewayModelKey(gatewayURL, providers.ProviderOpenAIGateway, "grok-4.6"))
	}
	checkListRefusals(t, map[string]listRefusalCase{
		"credits off with a caller-owned key": {
			providers: []string{providers.ProviderAnthropic, providers.ProviderOpenAI},
			decorate: func(ctx context.Context) context.Context {
				ctx = withKeys(ctx, &auth.ExternalAPIKey{Provider: providers.ProviderAnthropic, Plaintext: []byte("synthetic-byok")})
				return credentials.WithWeaveCreditsFunding(billing.WithWeaveCreditsDenied(ctx), http.Header{})
			},
			want:   map[string]string{"gpt-5.6-sol": "credits"},
			footer: []string{"refused (credits): Weave credits are off and no funded provider is reachable for this model."},
		},
		"gateway without an alias": {
			providers: []string{providers.ProviderAnthropicGateway},
			decorate: func(ctx context.Context) context.Context {
				return withKeys(ctx, gatewayKey(providers.ProviderAnthropicGateway, gatewayURL, "claude-opus-5"))
			},
			want: map[string]string{"claude-opus-5-5": "no alias"},
		},
		"gateway that does not serve its alias": {
			providers: []string{providers.ProviderOpenAIGateway},
			decorate:  withUnservingGateway,
			prepare:   rememberUnserved,
			want:      map[string]string{"grok-4.6": "not served", "claude-opus-5-5": "no alias"},
			footer:    []string{"- 1 refused (not served): the gateway reports this model is unavailable. Check the alias or pick another model.\n"},
		},
		"deployment override shadows the gateway's unserved models": {
			providers: []string{providers.ProviderOpenAIGateway},
			decorate:  withUnservingGateway,
			prepare: func(svc *Service) {
				rememberUnserved(svc)
				svc.WithExcludedModelsOverride([]string{"claude-haiku-4-5"})
			},
			want:  map[string]string{"claude-haiku-4-5": "excluded", "claude-opus-5-5": "no alias"},
			never: []string{"not served"},
		},
	})
}

// A cached gateway exclusion must never mask a refusal from the live binding check.
func TestListModels_PolicySnapshotKeepsProviderCause(t *testing.T) {
	svc := refusalCauseService(&panicOnCallProvider{}, providers.ProviderAnthropic)
	ctx := refusalCauseContext(requestcontext.ClientAppClaudeCode)
	resolver := listModelsResolver{
		force:          forceModelResolver{s: svc, surface: providers.ProviderAnthropic, headers: http.Header{}},
		policyExcluded: map[string]candidates.ExcludedBy{"gpt-5.6-sol": candidates.ExcludedByGateway},
	}

	_, refusal := resolver.Binding(ctx, "gpt-5.6-sol", providers.ProviderOpenAI)

	require.NotNil(t, refusal)
	assert.Equal(t, conversation.RefusedUnreachable, refusal.Cause)
}

// A model can pass the per-model funding check and still be refused when no
// funded provider is reachable on this request.
func TestListModels_CreditsOffWhenNoFundedProviderIsReachable(t *testing.T) {
	upstream := &panicOnCallProvider{}
	svc := refusalCauseService(upstream, providers.ProviderAnthropic)
	ctx := context.WithValue(refusalCauseContext(requestcontext.ClientAppCodex), credentials.ManagedSubscriptionProvidersContextKey{},
		map[auth.SubscriptionProvider]struct{}{auth.SubscriptionProviderCodex: {}})
	ctx = credentials.WithWeaveCreditsFunding(billing.WithWeaveCreditsDenied(credentials.WithCodexChatEndpoint(ctx)), http.Header{})
	force := forceModelResolver{s: svc, surface: providers.ProviderOpenAI, headers: http.Header{}}
	_, perModel := svc.forcedModelBinding(ctx, "gpt-5.6-sol", providers.ProviderOpenAI)
	require.Nil(t, perModel, "the per-model checks must pass so the reachability check decides")

	_, refusal := newListModelsResolver(ctx, force).Binding(ctx, "gpt-5.6-sol", providers.ProviderOpenAI)

	require.NotNil(t, refusal)
	assert.Equal(t, conversation.RefusedUnfunded, refusal.Cause)
	assert.Contains(t, codexListModelsReply(t, ctx, svc), "refused (credits): Weave credits are off and no funded provider is reachable for this model.")
	assert.Zero(t, upstream.calls.Load())
}

func TestListModels_CodexSaysWhyModelsAreRefused(t *testing.T) {
	upstream := &panicOnCallProvider{}
	svc := refusalCauseService(upstream, providers.ProviderAnthropic)
	ctx := refusalCauseContext(requestcontext.ClientAppCodex)
	reply := codexListModelsReply(t, ctx, svc)
	assert.Contains(t, reply, "Weave Router: models you can force.")
	assert.Contains(t, reply, "refused (no access): this key can't reach a provider for the model.")
	assert.Zero(t, upstream.calls.Load())
}

func codexListModelsReply(t *testing.T, ctx context.Context, svc *Service) string {
	t.Helper()
	body, err := json.Marshal(map[string]any{
		"model":  "gpt-5.6-sol",
		"stream": false,
		"input": []map[string]string{
			{"role": "user", "content": "$list-models"},
			{"role": "user", "content": "<skill>\n<name>list-models</name>\n</skill>"},
		},
	})
	require.NoError(t, err)
	rec := httptest.NewRecorder()
	require.NoError(t, svc.ProxyOpenAIResponses(ctx, body, rec, httptest.NewRequestWithContext(ctx, http.MethodPost, "/v1/responses", nil)))

	require.Equal(t, http.StatusOK, rec.Code)
	return rec.Body.String()
}

// The list names the plan, while the direct refusal keeps its wording.
func TestForceModel_RefusalTextIsUnchanged(t *testing.T) {
	upstream := &panicOnCallProvider{}
	svc := refusalCauseService(upstream, providers.ProviderAnthropic, providers.ProviderOpenRouter)
	ctx := entitlement.WithProductScope(refusalCauseContext(requestcontext.ClientAppClaudeCode), entitlement.PlanMax)

	reply := claudeCommandReply(t, ctx, svc, "/force-model claude-opus-5-5")

	assert.Contains(t, reply, "force-model rejected: claude-opus-5-5 is excluded on this installation · keeping automatic routing.")
	assert.NotContains(t, reply, "refused (", "cause labels belong to the list")
	assert.Zero(t, upstream.calls.Load())
}
